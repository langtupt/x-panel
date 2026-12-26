package apps

import (
	"context"
	"strings"

	"xpanel/apps/agent/internal/run"
)

func aptInstalled(pkg string) []string {
	out, err := run.Output(context.Background(), "dpkg-query", "-W", "-f=${Status}\t${Version}", pkg)
	if err != nil || !strings.HasPrefix(out, "install ok installed\t") {
		return nil
	}
	return []string{strings.TrimSpace(strings.SplitN(out, "\t", 2)[1])}
}
