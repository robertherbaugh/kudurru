package main

import (
	"github.com/robertherbaugh/kudurru/ee/agent/platform"
	"github.com/robertherbaugh/kudurru/ee/agent/platform/oslinux"
)

func newOS(opts platform.Options) (platform.OS, error) { return oslinux.New(opts) }
