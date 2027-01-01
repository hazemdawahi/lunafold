package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

// runSync is `lunafold sync flush|pause|resume|rescan [id]` and `lunafold sync reject
// <confirmationId>` over the control socket (config.md §3): flush takes a namespace and prints the
// reached heads; pause, resume and rescan take a space id, without one they act on every space.
// `pause --for 30m` ends after that time, and without it after syncPauseMs.
// `lunafold sync confirm <confirmationId>` goes to the router (confirmGuard). Without an id, confirm and reject are the owner's
// answer to the deletes that wait on this machine (deletes.go).
func runSync(ctx context.Context, e *Env, args []string) error {
	f, args, err := flags(args, "for")
	if err != nil {
		return err
	}
	length, hasLength := f["for"]
	if err := onlyFlags(f, "for"); err != nil {
		return err
	}
	if hasLength && (len(args) == 0 || args[0] != "pause") {
		return usageError{"--for goes with pause"}
	}
	if len(args) < 1 || len(args) > 2 {
		return usageError{"expected flush|pause|resume|rescan [id], confirm [confirmationId] or reject [confirmationId]"}
	}
	var id *string
	if len(args) == 2 {
		id = &args[1]
		if args[0] == "confirm" || args[0] == "reject" { // copied with the full stop of its sentence
			*id = strings.TrimSuffix(*id, ".")
		}
	}
	switch args[0] {
	case "flush":
		heads, err := e.client().Flush(ctx, id)
		if err != nil {
			return err
		}
		for _, ns := range slices.Sorted(maps.Keys(heads)) {
			e.printf("%s %d\n", ns, heads[ns])
		}
		return nil
	case "pause":
		d := contract.SyncPauseMs * time.Millisecond
		if hasLength {
			if d, err = time.ParseDuration(length); err != nil || d < time.Millisecond {
				return usageError{"--for takes a time such as 30m or 2h"}
			}
			if d > contract.SyncPauseMaxMs*time.Millisecond {
				return usageError{control.PauseTooLong}
			}
		}
		if err := e.client().Pause(ctx, id, d); err != nil {
			return err
		}
		w := e.words()
		e.printf("Sync is paused until %s.\n", w.At(w.Now.Add(d).UnixMilli()))
		return nil
	case "resume":
		if err := e.client().SyncControl(ctx, args[0], id); err != nil {
			return err
		}
		e.printf("Sync goes on.\n")
		return nil
	case "rescan":
		if err := e.client().SyncControl(ctx, args[0], id); err != nil {
			return err
		}
		e.printf("sync %s: done\n", args[0])
		return nil
	case "reject":
		if id == nil {
			return rejectDeletes(ctx, e)
		}
		g, err := e.client().RejectGuard(ctx, *id)
		if err != nil {
			return err
		}
		e.droppedChanges(g)
		return nil
	case "confirm":
		if id == nil {
			return confirmDeletes(ctx, e)
		}
		return confirmGuard(ctx, e, *id)
	}
	return usageError{"unknown sync action " + args[0]}
}

// confirmGuard is `lunafold sync confirm <confirmationId>`: POST /v1/guards/{id}/confirm applies changes the router
// holds (files-api.md §8.8, state.md §10.2). The device token looks the guard up first (GET /v1/guards), so an unknown
// or settled id needs no approval. Only the owner confirms, so like `lunafold devices revoke` it then gets an admin
// token through the device-authorization flow, kept in memory for this one call (auth.md §4.1–§4.2). The confirm is
// tried again when no answer came: a confirm the router applied answers already_resolved the next time.
// With a list of machines the computer's own token confirms, after the person's yes here (auth.md §13.2, trust.md §5.1): the hub gives no
// admin token any more.
func confirmGuard(ctx context.Context, e *Env, id string) error {
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	var list contract.GuardsResponse
	if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/guards?state=all", Retry: true}, &list); err != nil {
		return fmt.Errorf("nothing confirmed: %s", message(err))
	}
	i := slices.IndexFunc(list.Guards, func(g contract.GuardConfirmation) bool { return g.ConfirmationID == id })
	if i < 0 {
		return fmt.Errorf("nothing to confirm: no held changes with id %s (`lunafold status` lists them)", id)
	}
	if st := list.Guards[i].State; st != contract.GuardPending {
		return guardSettled(e, id, string(st))
	}
	if e.listed() {
		if wait, err := e.askChanges(ctx, list.Guards[i]); err != nil || wait {
			return err
		}
	} else {
		admin, err := e.adminToken(ctx, api, "confirm held changes "+id)
		if err != nil {
			return fmt.Errorf("nothing confirmed: %s", message(err))
		}
		api = api.WithToken(admin)
	}
	var out contract.GuardConfirmResponse
	_, err = api.Do(ctx, routerapi.Request{Method: http.MethodPost, Path: "/v1/guards/" + url.PathEscape(id) + "/confirm", Body: struct{}{}, Retry: true}, &out)
	var ce *contract.Error
	errors.As(err, &ce)
	switch {
	case err == nil:
		if e.listed() {
			e.tookChanges(list.Guards[i])
		} else {
			e.printf("confirmed %s: the held changes on %s are applied (seq %d)\n", id, out.Guard.Namespace, out.Result.Seq)
		}
		for _, r := range out.Result.Results {
			if r.Kept != nil {
				e.printf("%s\n", keptLine(r.Path, r.Kept))
			}
		}
		return nil
	case routerapi.Unreachable(err) || contract.IsCode(err, contract.CodeUnavailable):
		return fmt.Errorf("your hub did not answer, so your yes may not have reached it: %s. To see, type the command again", message(err))
	case contract.IsCode(err, contract.CodeNotFound):
		return fmt.Errorf("nothing to confirm: no held changes with id %s (`lunafold status` lists them)", id)
	case contract.IsCode(err, contract.CodeAlreadyResolved):
		by, _ := ce.Details["resolvedBy"].(string)
		if by == string(contract.GuardConfirmed) {
			// Pending at the lookup: this run's confirm whose answer was lost, or the web page just now.
			e.printf("confirmed %s: the held changes are applied\n", id)
			return nil
		}
		return guardSettled(e, id, by)
	case contract.IsCode(err, contract.CodeExpired):
		return guardSettled(e, id, string(contract.GuardExpired))
	case contract.IsCode(err, contract.CodeConflict):
		return fmt.Errorf("not applied: the files changed after these changes were held, so %s failed", id)
	}
	return err
}

// keptLine says what a confirmed folder delete left: the entries written into the folder while it waited stay
// (state.md §4.1, §9; the router names at most KeptPathsMax of them).
func keptLine(p string, k *contract.KeptEntries) string {
	what := "1 entry written into it while the delete waited stays"
	if k.Count != 1 {
		what = fmt.Sprintf("%d entries written into it while the delete waited stay", k.Count)
	}
	names := strings.Join(k.Paths[:min(len(k.Paths), 5)], ", ")
	if rest := k.Count - int64(min(len(k.Paths), 5)); rest > 0 {
		names += fmt.Sprintf(" and %d more", rest)
	}
	return fmt.Sprintf("%s was not removed: %s (%s); delete it again to remove them", p, what, names)
}

// guardSettled reports a guard that is no longer pending: already confirmed is success, anything else an error.
func guardSettled(e *Env, id, state string) error {
	switch state {
	case string(contract.GuardConfirmed):
		e.printf("nothing to confirm: %s was already confirmed\n", id)
		return nil
	case string(contract.GuardExpired):
		return fmt.Errorf("expired: %s ran out, so the held changes were not applied", id)
	case string(contract.GuardFailed):
		return fmt.Errorf("nothing to confirm: %s already failed (the files changed after these changes were held)", id)
	}
	return fmt.Errorf("nothing to confirm: %s was already %s", id, state)
}
