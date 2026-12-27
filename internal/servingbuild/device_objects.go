package servingbuild

import (
	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	public "github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/internal/config"
)

// DeviceObjects is what the administration of managed devices and the agent API read of one
// complete image (dev-docs/device-agent.md 8 and 5.9): the same devices, client groups and
// settings that the policy index of this image was compiled from, so that a config tag in a
// DNS answer and the config that an agent fetches always belong together. Everything is
// shared and must not be modified. It needs the containing lease only for currency.
type DeviceObjects struct {
	// Config are the settings of the node with the cluster settings of the image.
	Config *config.Config
	// ClusterID is the instance of the server while devices.instance is empty.
	ClusterID string
	Devices   []*devicev1.Device
	Tokens    []*devicev1.DeviceToken
	Groups    []*public.ClientGroup
}

// DeviceObjects returns the devices part of this image.
func (r *RuntimeOwner) DeviceObjects() DeviceObjects {
	if r == nil {
		return DeviceObjects{}
	}
	return r.devices
}
