package main

import "github.com/robertherbaugh/kudurru/ee/agent/cli"

// setDesktop does nothing: Linux has no clipboard that a program of root can read without
// another program. "kudurru-agent enroll -" takes a pasted link.
func setDesktop(*cli.Env) {}
