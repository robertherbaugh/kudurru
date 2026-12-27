package main

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/robertherbaugh/kudurru/ee/agent/cli"
)

func setDesktop(env *cli.Env) { env.Clipboard = clipboard }

// clipboard runs pbpaste, a part of the system, by its absolute path and with an empty
// environment (11.10, rule 4).
func clipboard() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/pbpaste")
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return "", errors.New("the clipboard cannot be read")
	}
	return string(out), nil
}
