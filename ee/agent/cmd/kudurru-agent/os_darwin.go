package main

import (
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/osdarwin"
)

func newOS(opts platform.Options) (platform.OS, error) { return osdarwin.New(opts) }
