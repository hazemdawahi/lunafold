// Package startkey makes the key that lets the router start and stop one server at AWS or Azure with every laptop off
// (power.md §8.1). The provider's own tool makes it with the owner's own sign-in. The key can do nothing else, and this
// computer keeps no copy: the secret is in the answer of one command and in what Make hands on, nowhere else.
package startkey

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Tool runs the provider's tool with one sign-in and returns what it printed (machinepower.Runner.Tool). Its errors are
// contract.PowerErrors with the tool's words.
type Tool = func(ctx context.Context, args ...string) ([]byte, error)

// Make makes the start key of the plan's server, which carries this machine's tag already, and hands it to give, which
// puts it into the router. When a step fails, give among them, what this run made is removed again, an older key goes on
// working, and the first error is returned. Once the router has the new key, one that was there before is deleted; when
// that fails, the error says it, the new key works, and the next Make or Remove deletes the old one. A key that another
// computer makes at the same time is left alone. PowerNoWay means that this server can have no start key.
func Make(ctx context.Context, tool Tool, p contract.PowerPlan, now func() time.Time, give func(context.Context, contract.StartKeyRequest) error) error {
	return newMaker(tool, p).make(ctx, now, give)
}

// Remove deletes the start key at the provider with all that belongs to it. What is not there is no error.
func Remove(ctx context.Context, tool Tool, p contract.PowerPlan) error {
	return newMaker(tool, p).remove(ctx)
}

type maker struct {
	tool          Tool
	p             contract.PowerPlan
	name          string        // of the IAM user or of the role, and what the names of the apps begin with
	retry, settle time.Duration // startKeyRetryMs, startKeySettleMs
	undo          []func(context.Context)
}

func newMaker(tool Tool, p contract.PowerPlan) *maker {
	return &maker{
		tool: tool, p: p, name: contract.PowerTag + "-" + p.MachineID,
		retry: contract.StartKeyRetryMs * time.Millisecond, settle: contract.StartKeySettleMs * time.Millisecond,
	}
}

// check is the first step of everything here: a plan without a machine would name the keys of all of them.
func (m *maker) check() error {
	if err := m.p.Check(); err != nil {
		return contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	return nil
}

func (m *maker) make(ctx context.Context, now func() time.Time, give func(context.Context, contract.StartKeyRequest) error) error {
	if err := m.check(); err != nil {
		return err
	}
	key := contract.StartKeyRequest{Provider: m.p.Provider, ID: m.p.ID, Region: m.p.Region, Account: m.p.Account}
	var deleteOld func(context.Context) error
	var err error
	switch m.p.Provider {
	case contract.HostAWS:
		deleteOld, err = m.makeAWS(ctx, &key)
	case contract.HostAzure:
		deleteOld, err = m.makeAzure(ctx, &key, now)
	default:
		err = noWay("only AWS and Azure can limit a key to one server")
	}
	if err == nil {
		err = give(ctx, key)
	}
	// The rest runs also when the caller stopped waiting, but not for ever.
	ctx, end := context.WithTimeout(context.WithoutCancel(ctx), contract.PowerCommandTimeoutMs*time.Millisecond)
	defer end()
	if err == nil {
		return deleteOld(ctx)
	}
	for _, step := range slices.Backward(m.undo) {
		step(ctx)
	}
	return err
}

func noWay(why string) error {
	return contract.PowerError{Class: contract.PowerNoWay, Message: why}
}

const policyName = "lunafold-start-stop"

// policy is all that the key may do at AWS. The second statement wins over every other policy, so that neither what the
// account opens to all its users nor what this user was given before counts. It leaves out what EC2 itself asks for in
// the user's name, as for the key of an encrypted disk. The first takes no temporary credentials: those would outlive a
// key that is deleted.
func (m *maker) policy() (string, error) {
	actions := []string{"ec2:StartInstances", "ec2:StopInstances"}
	raw, err := contract.Marshal(map[string]any{"Version": "2012-10-17", "Statement": []any{
		map[string]any{
			"Effect": "Allow", "Action": actions,
			"Resource": "arn:aws:ec2:" + m.p.Region + ":" + m.p.Account + ":instance/" + m.p.ID,
			"Condition": map[string]any{
				"StringEquals": map[string]string{"aws:ResourceTag/" + contract.PowerTag: m.p.MachineID},
				"Null":         map[string]string{"aws:TokenIssueTime": "true"},
			},
		},
		map[string]any{
			"Effect": "Deny", "NotAction": actions, "Resource": "*",
			"Condition": map[string]any{"BoolIfExists": map[string]string{"aws:ViaAWSService": "false"}},
		},
	}})
	return string(raw), err
}

// makeAWS makes an IAM user with one policy, once, and an access key.
func (m *maker) makeAWS(ctx context.Context, key *contract.StartKeyRequest) (deleteOld func(context.Context) error, err error) {
	if !contract.FieldAWSStartKeyRegion.Valid(m.p.Region) {
		return nil, noWay("no start key in the region " + m.p.Region)
	}
	var disks []string
	if err := m.ask(ctx, &disks, "ec2", "describe-volumes", "--filters", "Name=attachment.instance-id,Values="+m.p.ID,
		"--region", m.p.Region, "--query", "Volumes[].KmsKeyId", "--output", "json"); err != nil {
		return nil, err
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(disks))) {
		var by string
		err := m.ask(ctx, &by, "kms", "describe-key", "--key-id", id, "--region", m.p.Region, "--query", "KeyMetadata.KeyManager", "--output", "json")
		if err != nil && !is(err, contract.PowerNotAllowed) {
			return nil, err
		}
		if by != "AWS" {
			return nil, noWay("a disk is encrypted with your own KMS key, and a start needs rights on that key")
		}
	}
	policy, err := m.policy()
	if err != nil {
		return nil, err
	}
	if err = m.run(ctx, "iam", "create-user", "--user-name", m.name); !says(err, "EntityAlreadyExists") {
		if err == nil || maybe(err) {
			m.undo = append(m.undo, m.deleteUser)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := m.run(ctx, "iam", "put-user-policy", "--user-name", m.name, "--policy-name", policyName, "--policy-document", policy); err != nil {
		return nil, err
	}
	old, err := m.accessKeys(ctx)
	if err == nil && len(old) > 1 {
		// AWS allows two, and one of these is left from a run that could not clean up.
		err = m.deleteAccessKeys(ctx, old[:len(old)-1])
		old = old[len(old)-1:]
	}
	if err != nil {
		return nil, err
	}
	var access struct{ ID, Secret string }
	m.undo = append(m.undo, func(ctx context.Context) {
		made := []string{access.ID}
		if access.ID == "" { // its answer was lost, or none was made
			made, _ = m.accessKeys(ctx)
			made = slices.DeleteFunc(made, func(id string) bool { return slices.Contains(old, id) })
		}
		_ = m.deleteAccessKeys(ctx, made)
	})
	if err := m.ask(ctx, &access, "iam", "create-access-key", "--user-name", m.name,
		"--query", "AccessKey.{id:AccessKeyId,secret:SecretAccessKey}", "--output", "json"); err != nil {
		return nil, err
	}
	key.KeyID, key.Secret = access.ID, access.Secret
	return func(ctx context.Context) error { return m.deleteAccessKeys(ctx, old) }, complete(access.ID, access.Secret)
}

// accessKeys are the ids of the user's access keys, the oldest first.
func (m *maker) accessKeys(ctx context.Context) (ids []string, err error) {
	err = m.ask(ctx, &ids, "iam", "list-access-keys", "--user-name", m.name,
		"--query", "sort_by(AccessKeyMetadata,&CreateDate)[].AccessKeyId", "--output", "json")
	return ids, err
}

// deleteAccessKeys goes on after a failure and returns the first. A key that is gone already is none.
func (m *maker) deleteAccessKeys(ctx context.Context, ids []string) (first error) {
	for _, id := range ids {
		err := m.run(ctx, "iam", "delete-access-key", "--user-name", m.name, "--access-key-id", id)
		if first == nil && !says(err, "NoSuchEntity") {
			first = err
		}
	}
	return first
}

// deleteUser deletes the user and its policy when no access key is left. Another computer can have made one meanwhile, and
// that one needs both.
func (m *maker) deleteUser(ctx context.Context) {
	if ids, err := m.accessKeys(ctx); err == nil && len(ids) == 0 {
		_ = m.run(ctx, "iam", "delete-user-policy", "--user-name", m.name, "--policy-name", policyName)
		_ = m.run(ctx, "iam", "delete-user", "--user-name", m.name)
	}
}

// group is the VM's resource group, where its role lives. The group itself may be called "providers".
func (m *maker) group() string {
	return m.p.ID[:strings.LastIndex(m.p.ID, "/providers/")]
}

// makeAzure makes a role, once, and an app that has it at this VM, with one client secret. Each key is an app of its own
// with a ULID in its name, so that the names sort by time and nobody can guess the next one: az takes an app that has the
// name already as it is, whoever made it, and deletes its secrets.
func (m *maker) makeAzure(ctx context.Context, key *contract.StartKeyRequest, now func() time.Time) (deleteOld func(context.Context) error, err error) {
	role, err := contract.Marshal(map[string]any{
		"Name": m.name, "IsCustom": true, "Description": "Lunafold: start and stop one VM", "AssignableScopes": []string{m.group()},
		"Actions": []string{
			"Microsoft.Compute/virtualMachines/instanceView/read", "Microsoft.Compute/virtualMachines/start/action",
			"Microsoft.Compute/virtualMachines/deallocate/action", "Microsoft.Resources/tags/read",
			"Microsoft.Authorization/permissions/read",
		},
	})
	if err != nil {
		return nil, err
	}
	err = m.run(ctx, "role", "definition", "create", "--role-definition", string(role), "--output", "none")
	if says(err, "RoleDefinitionWithSameNameExists") {
		err = m.run(ctx, "role", "definition", "update", "--role-definition", string(role), "--output", "none")
	} else if err == nil || maybe(err) {
		m.undo = append(m.undo, func(ctx context.Context) {
			// Azure deletes no role that an app still has, so one that was there after all, or that another computer uses
			// by now, stays.
			_ = m.run(ctx, "role", "definition", "delete", "--name", m.name, "--scope", m.group(), "--output", "none")
		})
	}
	if err != nil {
		return nil, err
	}
	made := now()
	name := contract.NewID(m.name+"-", made)
	var access struct{ AppID, Password, Tenant string }
	m.undo = append(m.undo, func(ctx context.Context) {
		if access.AppID != "" {
			_ = m.deleteApp(ctx, access.AppID)
			return
		}
		_ = m.deleteApps(ctx, func(n string) bool { return n == name })
	})
	for began := time.Now(); ; {
		err = m.ask(ctx, &access, "ad", "sp", "create-for-rbac", "--name", name, "--role", m.name, "--scopes", m.p.ID,
			"--years", strconv.Itoa(contract.StartKeyAzureYears), "--output", "json")
		// "Role '...' doesn't exist.": Azure shows a new role only after a while.
		if !says(err, "doesn't exist") || time.Since(began) > m.settle {
			break
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(m.retry):
		}
	}
	if err != nil {
		return nil, err
	}
	ends := made.AddDate(contract.StartKeyAzureYears, 0, -1).UnixMilli() // a day early: clocks differ
	key.Tenant, key.KeyID, key.Secret, key.EndsAt = access.Tenant, access.AppID, access.Password, &ends
	deleteOld = func(ctx context.Context) error { return m.deleteApps(ctx, func(n string) bool { return n < name }) }
	return deleteOld, complete(access.Tenant, access.AppID, access.Password)
}

type app struct{ ID, Name string }

// apps are this machine's apps at Azure. One whose name only begins like theirs belongs to somebody else.
func (m *maker) apps(ctx context.Context) ([]app, error) {
	var list []app
	err := m.ask(ctx, &list, "ad", "app", "list", "--filter", "startswith(displayName,'"+m.name+"-')", "--query", "[].{id:appId,name:displayName}", "--output", "json")
	return slices.DeleteFunc(list, func(a app) bool {
		id, ok := strings.CutPrefix(a.Name, m.name+"-")
		return !ok || !contract.IsULID(id)
	}), err
}

// deleteApps goes on after a failure and returns the first.
func (m *maker) deleteApps(ctx context.Context, which func(name string) bool) error {
	apps, first := m.apps(ctx)
	for _, a := range apps {
		if which(a.Name) {
			first = cmp.Or(first, m.deleteApp(ctx, a.ID))
		}
	}
	return first
}

// deleteApp deletes an app, and first what it may do at the VM, which Azure would keep. The app's own end is the key's.
func (m *maker) deleteApp(ctx context.Context, id string) error {
	_ = m.run(ctx, "role", "assignment", "delete", "--assignee", id, "--role", m.name, "--scope", m.p.ID, "--output", "none")
	return m.run(ctx, "ad", "app", "delete", "--id", id, "--output", "none")
}

// complete is an error when a part of the key is missing.
func complete(parts ...string) error {
	if slices.Contains(parts, "") {
		return contract.PowerError{Class: contract.PowerFailed, Message: "the tool made a key and did not say it"}
	}
	return nil
}

// remove goes on after a failure and returns the first.
func (m *maker) remove(ctx context.Context) error {
	if err := m.check(); err != nil {
		return err
	}
	var first error
	step := func(err error, gone ...string) {
		if first == nil && !slices.ContainsFunc(gone, func(word string) bool { return says(err, word) }) {
			first = err
		}
	}
	switch m.p.Provider {
	case contract.HostAWS:
		ids, err := m.accessKeys(ctx)
		step(err, "NoSuchEntity")
		step(m.deleteAccessKeys(ctx, ids))
		step(m.run(ctx, "iam", "delete-user-policy", "--user-name", m.name, "--policy-name", policyName), "NoSuchEntity")
		step(m.run(ctx, "iam", "delete-user", "--user-name", m.name), "NoSuchEntity")
	case contract.HostAzure:
		step(m.run(ctx, "role", "assignment", "delete", "--role", m.name, "--scope", m.p.ID, "--output", "none"), "No matched assignments", "doesn't exist")
		apps, err := m.apps(ctx)
		step(err)
		for _, a := range apps {
			step(m.run(ctx, "ad", "app", "delete", "--id", a.ID, "--output", "none"))
		}
		step(m.run(ctx, "role", "definition", "delete", "--name", m.name, "--scope", m.group(), "--output", "none"))
	}
	return first
}

// ask runs the tool and reads its JSON.
func (m *maker) ask(ctx context.Context, into any, args ...string) error {
	out, err := m.tool(ctx, args...)
	if err == nil && json.Unmarshal(out, into) != nil {
		err = contract.PowerError{Class: contract.PowerFailed, Message: "the answer to " + args[1] + " is not JSON"}
	}
	return err
}

func (m *maker) run(ctx context.Context, args ...string) error {
	_, err := m.tool(ctx, args...)
	return err
}

func is(err error, class contract.PowerClass) bool {
	failed, ok := errors.AsType[contract.PowerError](err)
	return ok && failed.Class == class
}

// maybe reports whether a command that failed may have done its work all the same.
func maybe(err error) bool {
	return is(err, contract.PowerTimeout) || is(err, contract.PowerFailed) || is(err, contract.PowerUnreachable)
}

// says reports whether an error has the provider's own word for what happened.
func says(err error, word string) bool { return err != nil && strings.Contains(err.Error(), word) }
