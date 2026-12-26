package osdarwin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"time"
)

// run is the runner of a real Mac: an absolute path from programs.go, a list of
// arguments, an empty environment and no shell (11.10, rule 4 of
// dev-docs/device-agent.md).
func run(ctx context.Context, program string, args ...string) (string, error) {
	const most = 1 << 20
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: a constant of programs.go
	cmd.Env = []string{}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		// The arguments and the output may hold names of the network.
		return "", fmt.Errorf("%s: %w", filepath.Base(program), err)
	}
	if out.Len() > most {
		return "", errors.New(filepath.Base(program) + " said too much")
	}
	return out.String(), nil
}
