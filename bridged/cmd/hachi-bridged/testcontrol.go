//go:build testcontrol

package main

import (
	"github.com/hachi-hq/hachi-inbox/bridged/internal/bridges"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/fakenet"
	"github.com/hachi-hq/hachi-inbox/bridged/internal/testcontrol"
)

// A test-control build also runs the scripted fake network and serves /_test.
func init() {
	fn := fakenet.New()
	networks["fakenet"] = func() bridges.Network { return fakenet.Network(fn) }
	extraRoutes = testcontrol.Mount(fn)
}
