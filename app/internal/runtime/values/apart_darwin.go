package values

import (
	"context"
	"os"
)

func managed(ctx context.Context) bool {
	return saysYes(ask(ctx, "profiles", "status", "-type", "enrollment"), "mdm enrollment", "enrolled via dep")
}

func shared(ctx context.Context) bool {
	return macAdmins(ask(ctx, "dscl", ".", "-read", "/Groups/admin", "GroupMembership"), ask(ctx, "dscl", ".", "-list", "/Users", "UniqueID"), os.Getuid())
}
