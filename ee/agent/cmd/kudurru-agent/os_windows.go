package main

import (
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/oswin"
)

func newOS(opts platform.Options) (platform.OS, error) { return oswin.New(opts) }
