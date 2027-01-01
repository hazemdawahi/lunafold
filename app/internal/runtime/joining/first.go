package joining

import (
	"context"
	"errors"
	"net/http"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// Beginning is what list 1 says of the first computer.
type Beginning struct {
	Workspace string
	DeviceID  string
	Name      string
	Spaces    []contract.ListSpace
	Folders   map[string]string
}

// First makes list 1 of a new workspace with a new recovery code (trust.md §14). A run that was cut before the person had
// saved the code shows a new one; one that was cut after it sends the same list, and the code that he saved counts.
func (c *Computer) First(ctx context.Context, b Beginning) (err error) {
	defer func() { err = c.ended("This computer is in your list of machines.", err) }()
	if c.Disk.Removed() && c.Disk.Workspace() == b.Workspace { // off the list of another workspace it can begin its own
		return &Stop{CodeRemoved, "This computer was taken off your list of machines. Your files stay here.", again}
	}
	if c.Disk.Me() == "" || c.Disk.Workspace() != b.Workspace {
		// Another computer may have begun long ago: then no code is shown that counts for nothing.
		lists, err := allLists(ctx, c.Disk.Hub, 0)
		if err != nil {
			return hubSays(err)
		}
		if len(lists) > 0 {
			return &Stop{CodeTaken, "Another computer began here: " + c.firstAtHub(ctx) + ".", notYours}
		}
		if err := c.begin(ctx, b, false); err != nil {
			return err
		}
	}
	err = c.Disk.SendFirst(ctx, c.Disk.Hub.PutList)
	if errors.Is(err, signing.ErrNotFirst) {
		return &Stop{CodeTaken, "Another computer began here: " + c.firstAtHub(ctx) + ". The code that you just saved counts for nothing: throw it away.", notYours}
	}
	return sent(err)
}

// New is First after a recovery without any computer and without the code (trust.md §16.4). api has the admin token of the
// recovery. The lists of before are put aside at the hub.
func (c *Computer) New(ctx context.Context, b Beginning, api *routerapi.Client) (err error) {
	defer func() { err = c.ended("This computer is in your list of machines.", err) }()
	if !c.Disk.Unsent() || c.Disk.List().N != 1 {
		c.Ask.Tell("These files are from your cloud copy. Nobody can prove that they are as you left them.")
		if err := c.begin(ctx, b, true); err != nil {
			return err
		}
	}
	return sent(c.Disk.SendFirst(ctx, func(ctx context.Context, l contract.Signed) error {
		_, err := api.Do(ctx, routerapi.Request{Method: http.MethodPost, Path: "/v1/trust/new", Body: l, Retry: true}, nil)
		return err
	}))
}

// notYours: whoever has the Cloudflare account could have begun here, and the name is only the hub's word.
var notYours = "is it yours? Then run " + again + " again. If not, somebody is in your Cloudflare account: change its password"

func (c *Computer) firstAtHub(ctx context.Context) string {
	lists, err := allLists(ctx, c.Disk.Hub, 0)
	if err == nil && len(lists) > 0 {
		if l, _, err := signing.ReadList(c.Disk.Workspace(), lists[0]); err == nil {
			return l.Machines[0].Name
		}
	}
	return "nobody knows which"
}

func sent(err error) error {
	if err == nil {
		return nil
	}
	var s *Stop
	if err = hubSays(err); errors.As(err, &s) {
		return &Stop{CodeHub, "Your recovery code counts, but your cloud account did not take the list of your machines yet.", "run " + again + " again: it goes on from there"}
	}
	return err
}

// spaceName is what the owner calls his workspace.
func spaceName(l []contract.ListSpace) string {
	if len(l) == 0 {
		return ""
	}
	return l[0].Name
}

// begin shows the code, makes the key for the yes and writes list 1 down. The code is nowhere but on the screen. takes: the person takes
// the files of the cloud copy as they are. The file sync has to know that before it sees the list (trust.md §16.4).
func (c *Computer) begin(ctx context.Context, b Beginning, takes bool) error {
	keys, err := signing.NewKeys(c.Dir)
	if err != nil {
		return err
	}
	code := signing.NewCode()
	recovery, err := code.Keys(b.Workspace)
	if err != nil {
		return err
	}
	if err := c.Ask.ShowCode(ctx, code.Text()); err != nil {
		return err
	}
	name := plainName(b.Name)
	key, err := c.Ask.MakeKey(ctx, yes.Who{Workspace: b.Workspace, ID: b.DeviceID, Name: name, Space: spaceName(b.Spaces)})
	if err != nil {
		return err
	}
	at := c.clocks().now().UnixMilli()
	l, err := recovery.SignFirst(b.Workspace, contract.MachineList{At: at, Spaces: b.Spaces, Machines: []contract.Machine{{
		ID: b.DeviceID, Name: name, Kind: contract.KindComputer, Since: at, Day: keys.Day(), Seal: keys.Seal(),
		Yes: &key, Folders: b.Folders, Values: contract.ValuesScope{All: true}}}})
	if err != nil {
		return err
	}
	if takes {
		_, hash, err := signing.ReadList(b.Workspace, l)
		if err != nil {
			return err
		}
		if err := config.WriteFileAtomic(contract.RecoveredFile(c.Dir), []byte(hash+"\n"), 0o600); err != nil {
			return err
		}
	}
	return c.Disk.BeginFirst(b.Workspace, l)
}
