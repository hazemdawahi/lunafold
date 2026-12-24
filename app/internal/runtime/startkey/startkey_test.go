package startkey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const (
	name   = "lunafold-dev_01m3f0e8y8fyaaajtar921sh8d"
	secret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

// account is a stand-in of the owner's cloud account behind the provider's tool. It does what the commands say, as the
// real ones do it, notes every one, and fails where a test wants it.
type account struct {
	t *testing.T
	// disks are the KMS keys of the server's disks, by who manages them.
	disks map[string]string
	// late is how often a new role is still unknown.
	late int
	// fails are the errors of a command, by its first words.
	fails map[string]error
	// lost are the first words of a command that does its work, but whose answer never comes.
	lost string

	calls  []string
	user   bool
	policy string
	keys   []string // the oldest first
	role   string
	apps   []*cloudApp
	made   int // keys and apps so far
}

// cloudApp is one app at Azure. given: it has the role at the VM.
type cloudApp struct {
	id, name string
	given    bool
}

func said(class contract.PowerClass, words string) error {
	return contract.PowerError{Class: class, Message: words}
}

// option is the value after a flag.
func option(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 {
		return args[i+1]
	}
	return ""
}

func (a *account) tool(ctx context.Context, args ...string) ([]byte, error) {
	out, err := a.do(ctx, args...)
	if err == nil && a.lost != "" && strings.HasPrefix(strings.Join(args, " "), a.lost) {
		return nil, said(contract.PowerUnreachable, "Read timeout on endpoint URL")
	}
	return out, err
}

func (a *account) do(ctx context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	a.calls = append(a.calls, line)
	if strings.Contains(line, secret) {
		a.t.Errorf("the secret is an argument: %s", line)
	}
	for words, err := range a.fails {
		if strings.HasPrefix(line, words) {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		return nil, said(contract.PowerTimeout, "")
	}
	reply := func(v any) ([]byte, error) { return json.Marshal(v) }
	missing := said(contract.PowerFailed, "An error occurred (NoSuchEntity) when calling the operation: The user with name x cannot be found.")
	switch strings.Join(args[:min(3, len(args))], " ") {
	case "ec2 describe-volumes --filters":
		ids := []string{}
		for id := range a.disks {
			ids = append(ids, id, id)
		}
		return reply(ids)
	case "kms describe-key --key-id":
		return reply(a.disks[args[3]])
	case "iam create-user --user-name":
		if a.user {
			return nil, said(contract.PowerFailed, "An error occurred (EntityAlreadyExists) when calling the CreateUser operation: User with name x already exists.")
		}
		a.user = true
	case "iam put-user-policy --user-name":
		a.policy = option(args, "--policy-document")
	case "iam list-access-keys --user-name":
		if !a.user {
			return nil, missing
		}
		return reply(a.keys)
	case "iam delete-access-key --user-name":
		i := slices.Index(a.keys, option(args, "--access-key-id"))
		if i < 0 {
			return nil, missing
		}
		a.keys = slices.Delete(a.keys, i, i+1)
	case "iam create-access-key --user-name":
		if len(a.keys) == 2 {
			return nil, said(contract.PowerNoCapacity, "An error occurred (LimitExceeded) when calling the CreateAccessKey operation: Cannot exceed quota for AccessKeysPerUser: 2")
		}
		id := "AKIAIOSFODNN7EXAMPLE"
		if a.made++; a.made > 1 {
			id = fmt.Sprintf("AKIAIOSFODNN7EXAMP%02d", a.made)
		}
		a.keys = append(a.keys, id)
		return reply(map[string]string{"id": id, "secret": secret})
	case "iam delete-user-policy --user-name":
		if a.policy == "" {
			return nil, missing
		}
		a.policy = ""
	case "iam delete-user --user-name":
		if !a.user {
			return nil, missing
		}
		if a.policy != "" || len(a.keys) != 0 {
			return nil, said(contract.PowerFailed, "DeleteConflict")
		}
		a.user = false

	case "role definition create":
		if a.role != "" {
			return nil, said(contract.PowerFailed, "(RoleDefinitionWithSameNameExists) A custom role with the same name already exists in this directory.")
		}
		a.role = option(args, "--role-definition")
	case "role definition update":
		a.role = option(args, "--role-definition")
	case "ad sp create-for-rbac":
		// az takes the app that has the name already, and looks for the role only when the app is there.
		app := (*cloudApp)(nil)
		for _, other := range a.apps {
			if other.name == option(args, "--name") {
				app = other
			}
		}
		if app == nil {
			a.made++
			app = &cloudApp{id: "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", name: option(args, "--name")}
			if a.made > 1 {
				app.id = fmt.Sprintf("aaaaaaaa-bbbb-4ccc-8ddd-%012d", a.made)
			}
			a.apps = append(a.apps, app)
		}
		if a.late > 0 {
			a.late--
			return nil, said(contract.PowerFailed, "Role '"+name+"' doesn't exist.")
		}
		app.given = true
		return reply(map[string]string{"appId": app.id, "displayName": app.name, "password": secret, "tenant": "66666666-7777-4888-9999-000000000000"})
	case "role assignment delete":
		if a.role == "" {
			return nil, said(contract.PowerFailed, "Role '"+name+"' doesn't exist.")
		}
		found := false
		for _, app := range a.apps {
			if to := option(args, "--assignee"); to == "" || to == app.id {
				found, app.given = found || app.given, false
			}
		}
		if !found {
			return nil, said(contract.PowerFailed, "No matched assignments were found to delete")
		}
	case "ad app list":
		// "--display-name" would list by the start of the name too.
		start, ok := strings.CutPrefix(option(args, "--filter"), "startswith(displayName,'")
		if start, ok = strings.CutSuffix(start, "')"); !ok || start == "" {
			a.t.Errorf("a list of other apps: %s", line)
		}
		list := []map[string]string{}
		for _, app := range a.apps {
			if strings.HasPrefix(app.name, start) {
				list = append(list, map[string]string{"id": app.id, "name": app.name})
			}
		}
		return reply(list)
	case "ad app delete":
		a.apps = slices.DeleteFunc(a.apps, func(app *cloudApp) bool { return app.id == option(args, "--id") })
	case "role definition delete":
		if slices.ContainsFunc(a.apps, func(app *cloudApp) bool { return app.given }) {
			return nil, said(contract.PowerFailed, "(RoleDefinitionHasAssignments)")
		}
		a.role = ""
	default:
		a.t.Errorf("a command nobody expects: %s", line)
	}
	return nil, nil
}

// left is what the account still has.
func (a *account) left() string {
	apps := []string{}
	for _, app := range a.apps {
		apps = append(apps, fmt.Sprintf("%s given %v", app.name, app.given))
	}
	return fmt.Sprintf("user %v policy %v keys %v role %v apps %q", a.user, a.policy != "", a.keys, a.role != "", apps)
}

const nothing = `user false policy false keys [] role false apps []`

func example(t *testing.T, file string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "power", file+".json"))
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func plan(t *testing.T, provider string) (p contract.PowerPlan) {
	example(t, "PowerPlan."+provider, &p)
	return p
}

func clock() time.Time { return time.UnixMilli(1797431405000) }

// quick is a maker that does not wait for Azure.
func quick(a *account, p contract.PowerPlan) *maker {
	m := newMaker(a.tool, p)
	m.retry, m.settle = time.Millisecond, time.Hour
	return m
}

// router takes a key.
func router(context.Context, contract.StartKeyRequest) error { return nil }

func classOf(err error) contract.PowerClass {
	failed, _ := errors.AsType[contract.PowerError](err)
	return failed.Class
}

func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := errors.Join(json.Unmarshal([]byte(got), &g), json.Unmarshal([]byte(want), &w)); err != nil || !reflect.DeepEqual(g, w) {
		t.Errorf("%s\nwant %s (%v)", got, want, err)
	}
}

func sameCalls(t *testing.T, a *account, want ...string) {
	t.Helper()
	if !slices.Equal(a.calls, want) {
		t.Errorf("ran %q\nwant %q", a.calls, want)
	}
	a.calls = nil
}

// The commands at AWS, in order, the policy of power.md §8.1 with the ids of this server and nothing else, and the
// contract's example as the key. The next key takes this one's place once the router has it, and not before.
func TestMakeAWS(t *testing.T) {
	ctx, p := context.Background(), plan(t, "aws")
	a := &account{t: t, disks: map[string]string{"arn:aws:kms:us-east-1:111122223333:key/1": "AWS"}}
	var want, got contract.StartKeyRequest
	example(t, "StartKeyRequest.aws", &want)
	if err := Make(ctx, a.tool, p, clock, func(_ context.Context, key contract.StartKeyRequest) error { got = key; return nil }); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v (%v), want %+v", got, err, want)
	}
	policy := a.policy
	sameJSON(t, policy, `{ "Version": "2012-10-17", "Statement": [
	  { "Effect": "Allow", "Action": ["ec2:StartInstances", "ec2:StopInstances"],
	    "Resource": "arn:aws:ec2:us-east-1:111122223333:instance/i-0123456789abcdef0",
	    "Condition": { "StringEquals": { "aws:ResourceTag/lunafold": "dev_01m3f0e8y8fyaaajtar921sh8d" }, "Null": { "aws:TokenIssueTime": "true" } } },
	  { "Effect": "Deny", "NotAction": ["ec2:StartInstances", "ec2:StopInstances"], "Resource": "*",
	    "Condition": { "BoolIfExists": { "aws:ViaAWSService": "false" } } }] }`)
	if len(policy) > 2048 {
		t.Errorf("the policy has %d characters, and AWS takes 2048", len(policy))
	}
	const list = "iam list-access-keys --user-name " + name + " --query sort_by(AccessKeyMetadata,&CreateDate)[].AccessKeyId --output json"
	const create = "iam create-access-key --user-name " + name + " --query AccessKey.{id:AccessKeyId,secret:SecretAccessKey} --output json"
	put := "iam put-user-policy --user-name " + name + " --policy-name lunafold-start-stop --policy-document " + policy
	sameCalls(t, a,
		"ec2 describe-volumes --filters Name=attachment.instance-id,Values=i-0123456789abcdef0 --region us-east-1 --query Volumes[].KmsKeyId --output json",
		"kms describe-key --key-id arn:aws:kms:us-east-1:111122223333:key/1 --region us-east-1 --query KeyMetadata.KeyManager --output json",
		"iam create-user --user-name "+name, put, list, create,
	)

	a.disks = nil
	again := func(_ context.Context, key contract.StartKeyRequest) error {
		if key.KeyID != "AKIAIOSFODNN7EXAMP02" || !slices.Equal(a.keys, []string{"AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMP02"}) {
			t.Errorf("while the router takes %s the user has %v", key.KeyID, a.keys)
		}
		return nil
	}
	if err := Make(ctx, a.tool, p, clock, again); err != nil || !slices.Equal(a.keys, []string{"AKIAIOSFODNN7EXAMP02"}) {
		t.Errorf("again: %v, %s", err, a.left())
	}
	sameCalls(t, a,
		"ec2 describe-volumes --filters Name=attachment.instance-id,Values=i-0123456789abcdef0 --region us-east-1 --query Volumes[].KmsKeyId --output json",
		"iam create-user --user-name "+name, put, list, create,
		"iam delete-access-key --user-name "+name+" --access-key-id AKIAIOSFODNN7EXAMPLE",
	)

	// Two keys are all that AWS allows: one of them is left from a run that could not clean up.
	a.keys = []string{"AKIALEFTOVER", "AKIAIOSFODNN7EXAMP02"}
	third := func(context.Context, contract.StartKeyRequest) error {
		if !slices.Equal(a.keys, []string{"AKIAIOSFODNN7EXAMP02", "AKIAIOSFODNN7EXAMP03"}) {
			t.Errorf("while the router takes the third the user has %v", a.keys)
		}
		return nil
	}
	if err := Make(ctx, a.tool, p, clock, third); err != nil || !slices.Equal(a.keys, []string{"AKIAIOSFODNN7EXAMP03"}) {
		t.Errorf("a third time: %v, %s", err, a.left())
	}
}

// The commands at Azure, the role of power.md §8.1 for this VM's group, and a new role that Azure does not show yet. The
// next key is an app of its own, and the first one goes once the router has it.
func TestMakeAzure(t *testing.T) {
	const vm = "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/Build_Farm(eu)/providers/Microsoft.Compute/virtualMachines/build-box"
	ctx, p := context.Background(), plan(t, "azure")
	a := &account{t: t, late: 2}
	var want, got contract.StartKeyRequest
	example(t, "StartKeyRequest.azure", &want)
	ends := time.Date(2027, 12, 15, 0, 0, 0, 0, time.UTC).UnixMilli() // a year from 2026-12-16, less one day
	want.EndsAt, want.Secret = &ends, secret
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	take := func(_ context.Context, key contract.StartKeyRequest) error { got = key; return nil }
	if err := quick(a, p).make(ctx, func() time.Time { return now }, take); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v (%v), want %+v", got, err, want)
	}
	role := a.role
	sameJSON(t, role, `{ "Name": "`+name+`", "IsCustom": true, "Description": "Lunafold: start and stop one VM",
	  "AssignableScopes": ["/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/Build_Farm(eu)"],
	  "Actions": ["Microsoft.Compute/virtualMachines/instanceView/read", "Microsoft.Compute/virtualMachines/start/action",
	  "Microsoft.Compute/virtualMachines/deallocate/action", "Microsoft.Resources/tags/read", "Microsoft.Authorization/permissions/read"] }`)
	// The name of the newest app: this machine's, and an id that begins with the time.
	app := func() string {
		n := a.apps[len(a.apps)-1].name
		if start := name + "-" + contract.NewULID(now)[:10]; !strings.HasPrefix(n, start) || !contract.IsULID(n[len(name)+1:]) {
			t.Errorf("an app named %q, want %q and 16 random characters", n, start)
		}
		return n
	}
	make := func(app string) string {
		return "ad sp create-for-rbac --name " + app + " --role " + name + " --scopes " + vm + " --years 1 --output json"
	}
	const list = "ad app list --filter startswith(displayName,'" + name + "-') --query [].{id:appId,name:displayName} --output json"
	sameCalls(t, a, "role definition create --role-definition "+role+" --output none", make(app()), make(app()), make(app()), list)

	a.apps = append(a.apps, &cloudApp{id: "other", name: name + "-of-a-colleague"}, &cloudApp{id: "third", name: "lunafold-website"})
	now = now.Add(time.Hour)
	again := func(_ context.Context, key contract.StartKeyRequest) error {
		if len(a.apps) != 4 || !a.apps[0].given || a.apps[3].id != key.KeyID {
			t.Errorf("while the router takes %s: %s", key.KeyID, a.left())
		}
		return nil
	}
	if err := quick(a, p).make(ctx, func() time.Time { return now }, again); err != nil {
		t.Errorf("again: %v", err)
	}
	sameCalls(t, a, "role definition create --role-definition "+role+" --output none", "role definition update --role-definition "+role+" --output none",
		make(app()), list,
		"role assignment delete --assignee aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee --role "+name+" --scope "+vm+" --output none",
		"ad app delete --id aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee --output none")
	if got, want := a.left(), fmt.Sprintf("user false policy false keys [] role true apps %q", []string{name + "-of-a-colleague given false", "lunafold-website given false", app() + " given true"}); got != want {
		t.Errorf("left %s\nwant %s", got, want)
	}
}

// Whatever step fails, the account is as it was: nothing is left of a first key, and a second one that failed leaves the
// first one alone, which the router still has. The first error comes back.
func TestMakeUndoes(t *testing.T) {
	ctx := context.Background()
	refused, broken, away := said(contract.PowerNotAllowed, "AccessDenied"), said(contract.PowerTimeout, ""), said(contract.PowerUnreachable, "Could not connect")
	for _, c := range []struct {
		provider, step string
		err            error
	}{
		{"aws", "ec2 describe-volumes", refused}, {"aws", "iam create-user", refused}, {"aws", "iam create-user", broken}, {"aws", "iam create-user", away},
		{"aws", "iam put-user-policy", refused}, {"aws", "iam put-user-policy", away}, {"aws", "iam create-access-key", refused},
		{"aws", "iam create-access-key", broken}, {"aws", "the router", away},
		{"azure", "role definition create", refused}, {"azure", "role definition create", broken}, {"azure", "role definition update", away},
		{"azure", "ad sp create-for-rbac", refused}, {"azure", "ad sp create-for-rbac", away}, {"azure", "the router", refused},
	} {
		for _, before := range []string{"no key", "a key"} {
			p, a := plan(t, c.provider), &account{t: t, disks: map[string]string{}}
			if before == "a key" {
				if err := quick(a, p).make(ctx, clock, router); err != nil {
					t.Fatal(err)
				}
			}
			was, give := a.left(), router
			if c.step == "the router" {
				give = func(context.Context, contract.StartKeyRequest) error { return c.err }
			}
			a.fails = map[string]error{c.step: c.err}
			err := quick(a, p).make(ctx, func() time.Time { return clock().Add(time.Hour) }, give)
			if c.step == "role definition update" && before == "no key" {
				continue // that role is made, not changed
			}
			if !errors.Is(err, c.err) || a.left() != was {
				t.Errorf("%s, %s fails (%v), with %s: %v\nbefore: %s\nafter:  %s\nran %q", c.provider, c.step, c.err, before, err, was, a.left(), a.calls)
			}
			if c.step == "the router" || before == "a key" && (c.step == "iam create-user" || c.step == "role definition create") {
				continue // those say that the user, or the role, is there already
			}
			// The same step does its work, and only its answer is lost.
			a.fails, a.lost, a.calls = nil, c.step, nil
			if err := quick(a, p).make(ctx, func() time.Time { return clock().Add(time.Hour) }, give); classOf(err) != contract.PowerUnreachable || a.left() != was {
				t.Errorf("%s, the answer to %s is lost, with %s: %v\nbefore: %s\nafter:  %s\nran %q", c.provider, c.step, before, err, was, a.left(), a.calls)
			}
		}
	}

	// A step back that fails does not keep the others.
	a := &account{t: t, fails: map[string]error{"iam create-access-key": refused, "iam delete-user-policy": broken}}
	if err := quick(a, plan(t, "aws")).make(ctx, clock, router); !errors.Is(err, refused) || !strings.HasPrefix(a.calls[len(a.calls)-1], "iam delete-user ") {
		t.Errorf("removing fails: %v after %q", err, a.calls)
	}

	// The caller stops waiting for Azure's new role.
	waiting, end := context.WithCancel(ctx)
	a = &account{t: t, late: 1 << 30}
	m := quick(a, plan(t, "azure"))
	m.tool = func(ctx context.Context, args ...string) ([]byte, error) {
		if len(a.calls) == 5 {
			end()
		}
		return a.tool(ctx, args...)
	}
	if err := m.make(waiting, clock, router); err == nil || a.left() != nothing {
		t.Errorf("the caller stopped: %v, %s", err, a.left())
	}
	// Azure never shows it.
	a = &account{t: t, late: 1 << 30}
	m = quick(a, plan(t, "azure"))
	m.settle = 20 * time.Millisecond
	if err := m.make(ctx, clock, router); !says(err, "doesn't exist") || a.left() != nothing {
		t.Errorf("a role that never shows: %v, %s", err, a.left())
	}
	// The tool ends well and prints no key: the router gets none.
	m.tool = func(_ context.Context, args ...string) ([]byte, error) {
		if slices.Contains(args, "create-for-rbac") {
			return []byte(`{}`), nil
		}
		return []byte(`[]`), nil
	}
	given := false
	if err := m.make(ctx, clock, func(context.Context, contract.StartKeyRequest) error { given = true; return nil }); classOf(err) != contract.PowerFailed || given {
		t.Errorf("no key in the answer: %v, given %v", err, given)
	}
}

// Two computers make a key at the same time: the second one's is in the router before the first one is done. The first
// one, whose key the router took a moment before or refuses now, leaves the second key alone with all that it needs.
func TestMakeBesideAnother(t *testing.T) {
	ctx := context.Background()
	later := func() time.Time { return clock().Add(time.Millisecond) }
	for _, provider := range []string{"aws", "azure"} {
		for _, refusal := range []error{nil, said(contract.PowerFailed, "the start key was replaced meanwhile")} {
			p, a, second := plan(t, provider), &account{t: t, disks: map[string]string{}}, ""
			give := func(context.Context, contract.StartKeyRequest) error {
				if err := quick(a, p).make(ctx, later, router); err != nil {
					t.Error(err)
				}
				if second = a.left(); a.made != 2 || len(a.keys)+len(a.apps) != 1 {
					t.Errorf("%s, after the second key: %s", provider, second)
				}
				return refusal
			}
			if err := quick(a, p).make(ctx, clock, give); !errors.Is(err, refusal) || a.left() != second {
				t.Errorf("%s, the first key ends with %v: %v\nleft %s\nwant %s\nran %q", provider, refusal, err, a.left(), second, a.calls)
			}
		}
	}
}

// An old key that cannot be deleted is an error beside a new key that works, and the next one takes it away.
func TestMakeLeavesAnOldKey(t *testing.T) {
	ctx := context.Background()
	for provider, words := range map[string]string{"aws": "iam delete-access-key", "azure": "ad app delete"} {
		p, a := plan(t, provider), &account{t: t, disks: map[string]string{}}
		for i, want := range []struct {
			fails map[string]error
			class contract.PowerClass
			keys  int
		}{{nil, "", 1}, {map[string]error{words: said(contract.PowerNotAllowed, "AccessDenied")}, contract.PowerNotAllowed, 2}, {nil, "", 1}} {
			a.fails = want.fails
			given := 0
			now := func() time.Time { return clock().Add(time.Duration(i) * time.Millisecond) }
			err := quick(a, p).make(ctx, now, func(context.Context, contract.StartKeyRequest) error { given++; return nil })
			if classOf(err) != want.class || given != 1 || len(a.keys)+len(a.apps) != want.keys {
				t.Errorf("%s, key %d: %v, given %d times, left %s", provider, i+1, err, given, a.left())
			}
		}
	}
}

// Where a key would need more rights, or the provider cannot limit it, none is made and nothing is changed.
func TestNoStartKey(t *testing.T) {
	aws, china := plan(t, "aws"), plan(t, "aws")
	china.Region = "cn-north-1"
	kms := func(by string) map[string]string { return map[string]string{"arn:1": "AWS", "arn:2": by} }
	for why, c := range map[string]struct {
		p     contract.PowerPlan
		a     account
		class contract.PowerClass
	}{
		"a disk with the owner's own key":  {aws, account{disks: kms("CUSTOMER")}, contract.PowerNoWay},
		"a key he may not look at":         {aws, account{disks: kms("AWS"), fails: map[string]error{"kms": said(contract.PowerNotAllowed, "AccessDenied")}}, contract.PowerNoWay},
		"a key nobody could look at now":   {aws, account{disks: kms("AWS"), fails: map[string]error{"kms": said(contract.PowerUnreachable, "Could not connect")}}, contract.PowerUnreachable},
		"a region with an API of its own":  {china, account{}, contract.PowerNoWay},
		"a provider without such a key":    {plan(t, "hetzner"), account{}, contract.PowerNoWay},
		"a server at home":                 {plan(t, "home"), account{}, contract.PowerNoWay},
		"a plan that is not one":           {contract.PowerPlan{MachineID: aws.MachineID, Provider: "aws", ID: "--x"}, account{}, contract.PowerFailed},
		"an answer that is no JSON at all": {aws, account{disks: kms("AWS")}, contract.PowerFailed},
	} {
		c.a.t = t
		tool := c.a.tool
		if strings.HasPrefix(why, "an answer") {
			tool = func(context.Context, ...string) ([]byte, error) { return []byte("<html>"), nil }
		}
		give := func(context.Context, contract.StartKeyRequest) error { t.Errorf("%s: a key", why); return nil }
		if err := Make(context.Background(), tool, c.p, clock, give); classOf(err) != c.class {
			t.Errorf("%s: %v, want %s", why, err, c.class)
		}
		if c.a.left() != nothing || slices.ContainsFunc(c.a.calls, func(call string) bool { return strings.HasPrefix(call, "iam") }) {
			t.Errorf("%s: ran %q", why, c.a.calls)
		}
	}
}

func TestRemove(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{"aws", "azure"} {
		p := plan(t, provider)
		a := &account{t: t, disks: map[string]string{}}
		if err := quick(a, p).make(ctx, clock, router); err != nil {
			t.Fatal(err)
		}
		for _, when := range []string{"a key", "nothing"} {
			if err := Remove(ctx, a.tool, p); err != nil || a.left() != nothing {
				t.Errorf("%s, %s: %v, left %s", provider, when, err, a.left())
			}
		}
		// One step that fails does not keep the others, and is reported.
		if err := quick(a, p).make(ctx, clock, router); err != nil {
			t.Fatal(err)
		}
		a.calls = nil
		a.fails = map[string]error{"iam delete-access-key": said(contract.PowerNotAllowed, "no"), "ad app delete": said(contract.PowerNotAllowed, "no")}
		if err := Remove(ctx, a.tool, p); classOf(err) != contract.PowerNotAllowed || len(a.calls) != 4 {
			t.Errorf("%s: %v after %q", provider, err, a.calls)
		}
	}
	if err := Remove(ctx, nil, plan(t, "hetzner")); err != nil {
		t.Errorf("a provider without start keys: %v", err)
	}
}

// Only this machine's own go: not those of the other machines, whose names begin the same, and nothing at all for a plan
// that names no machine.
func TestRemoveTouchesNothingElse(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{"aws", "azure"} {
		p := plan(t, provider)
		p.MachineID = ""
		if err := Remove(ctx, func(context.Context, ...string) ([]byte, error) { t.Error("a command"); return nil, nil }, p); classOf(err) != contract.PowerFailed {
			t.Errorf("%s, a plan without a machine: %v", provider, err)
		}
	}
	others := []string{name + "-of-a-colleague", contract.NewID("lunafold-dev_01m3f0e8y8fyaaajtar921sh8e-", clock()), "lunafold-website"}
	a := &account{t: t, role: "x"}
	for _, n := range append([]string{contract.NewID(name+"-", clock()), contract.NewID(name+"-", clock())}, others...) {
		a.apps = append(a.apps, &cloudApp{id: n, name: n})
	}
	if err := Remove(ctx, a.tool, plan(t, "azure")); err != nil {
		t.Error(err)
	}
	var left []string
	for _, app := range a.apps {
		left = append(left, app.name)
	}
	if !slices.Equal(left, others) {
		t.Errorf("left %q, want %q", left, others)
	}

	// A resource group may be called "providers".
	p := plan(t, "azure")
	p.ID = strings.Replace(p.ID, "Build_Farm(eu)", "providers", 1)
	if got, want := newMaker(nil, p).group(), "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/providers"; got != want {
		t.Errorf("group %s, want %s", got, want)
	}
}
