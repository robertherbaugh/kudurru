package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	devicev1 "github.com/robertherbaugh/kudurru/api/devicekinds/v1alpha1"
	"github.com/robertherbaugh/kudurru/api/v1alpha1"
	"github.com/robertherbaugh/kudurru/ee/devices"
	"github.com/robertherbaugh/kudurru/internal/api"
	"github.com/robertherbaugh/kudurru/internal/apiclient"
	"github.com/robertherbaugh/kudurru/internal/auth/session"
	"github.com/robertherbaugh/kudurru/internal/cli"
	"github.com/robertherbaugh/kudurru/internal/config"
	"github.com/robertherbaugh/kudurru/internal/devicecred"
	"github.com/robertherbaugh/kudurru/internal/deviceproto"
	"github.com/robertherbaugh/kudurru/internal/devicetls"
	"github.com/robertherbaugh/kudurru/internal/version"
)

// newDevicesCmd is `kudurru devices`: the administration of managed devices over the
// /devices routes, and the offline provisioning for static nodes (dev-docs/device-agent.md
// 8.6). A secret goes to the standard output or into a new file with mode 0600; no
// command takes one as an argument.
func newDevicesCmd(o *cliOpts) *cobra.Command {
	cmd := &cobra.Command{Use: "devices", Short: "Enroll and manage laptops and phones that use this server from any network", Long: `Enroll and manage managed devices: laptops with the kudurru agent, and phones and
computers with a DNS over HTTPS profile, which use this server from any network.

A device is named by its ID or by its name. Every command except "devices
provision" uses the API and needs the devices permissions (devices.read,
devices.write, devices.enroll, devices.approve, devices.delete).

An enrollment link and a profile hold a secret. They are printed once, or written
to a new file that only you can read; the server keeps nothing but a digest.`}
	cmd.AddCommand(newDevicesListCmd(o), newDevicesGetCmd(o))
	cmd.AddCommand(newDevicesChangeCmds(o)...)
	cmd.AddCommand(newDevicesAddCmd(o, "add", "Create a link that enrolls a laptop, and print the commands to run there"),
		newDevicesTokensCmd(o), newDevicesProfileCmd(o), newDevicesSetupCmd(o), newDevicesRemovalCodeCmd(o), newDevicesProvisionCmd(o))
	return cmd
}

func newDevicesListCmd(o *cliOpts) *cobra.Command {
	var state, group, query string
	cmd := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List devices with their status", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := o.client()
			if err != nil {
				return err
			}
			q := url.Values{"limit": {strconv.Itoa(api.MaxDevicePage)}}
			for name, value := range map[string]string{"state": state, "group": group, "q": query} {
				if value != "" {
					q.Set(name, value)
				}
			}
			all := api.DeviceList{Items: []api.DeviceInfo{}}
			for {
				var page api.DeviceList
				if err := c.Get(cmd.Context(), "/devices", q, &page); err != nil {
					return err
				}
				all.Items, all.Enrollment, all.Nodes = append(all.Items, page.Items...), page.Enrollment, page.Nodes
				all.Partial = all.Partial || page.Partial
				if page.Continue == "" {
					break
				}
				q.Set("continue", page.Continue)
			}
			if all.Partial {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "note: a node did not answer; the status of a device may be older than it says")
			}
			return o.render(cmd, all, func(wide bool) (*cli.Table, error) { return devicesTable(all.Items, wide), nil })
		},
	}
	cmd.Flags().StringVar(&state, "state", "", "only active, pending or disabled devices")
	cmd.Flags().StringVar(&group, "group", "", "only devices of this client group (namespace/name)")
	cmd.Flags().StringVar(&query, "query", "", "only devices whose ID, name or owner contains this text")
	return cmd
}

func devicesTable(items []api.DeviceInfo, wide bool) *cli.Table {
	t := &cli.Table{Headers: []string{"ID", "NAME", "GROUP", "STATE", "PLATFORM", "PROTECTION", "LAST SEEN"}}
	if wide {
		t.Headers = append(t.Headers, "OWNER", "DISPLAY NAME", "KIND", "AGENT", "ENROLLED")
	}
	for i := range items {
		d := &items[i]
		protection, seen, agent := "-", "-", "-"
		if s := d.Status; s != nil {
			protection, seen, agent = orDash(s.Protection), formatTime(s.LastSeen), orDash(s.AgentVersion)
			if s.Reason != "" {
				protection += " (" + s.Reason + ")"
			}
		}
		row := []string{d.ID, d.Name, d.Group, d.State, d.Platform, protection, seen}
		if wide {
			row = append(row, orDash(d.Owner), orDash(d.DisplayName), d.Kind, agent, formatTime(d.EnrolledAt))
		}
		t.Add(row...)
	}
	return t
}

func newDevicesGetCmd(o *cliOpts) *cobra.Command {
	return &cobra.Command{
		Use: "get ID", Short: "Show one device", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := o.client()
			if err != nil {
				return err
			}
			d, err := findDevice(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			return o.render(cmd, d, func(bool) (*cli.Table, error) { return devicesTable([]api.DeviceInfo{*d}, true), nil })
		},
	}
}

// findDevice reads the device with an ID, or else the one with a name. A name can look
// like an ID; the ID wins, because the server gives it and the owner of a machine cannot
// choose it.
func findDevice(ctx context.Context, c *apiclient.Client, arg string) (*api.DeviceInfo, error) {
	if devicecred.ValidID(arg) {
		var d api.DeviceInfo
		err := c.Get(ctx, "/devices/"+arg, nil, &d)
		if err == nil {
			return &d, nil
		}
		if !apiclient.IsKey(err, "not_found") {
			return nil, err
		}
	}
	if !deviceproto.ValidName(arg) {
		return nil, fmt.Errorf("%q is not the ID or the name of a device", arg)
	}
	q := url.Values{"q": {arg}, "limit": {strconv.Itoa(api.MaxDevicePage)}}
	for {
		var page api.DeviceList
		if err := c.Get(ctx, "/devices", q, &page); err != nil {
			return nil, err
		}
		for i := range page.Items {
			if page.Items[i].Name == arg {
				return &page.Items[i], nil
			}
		}
		if page.Continue == "" {
			return nil, fmt.Errorf("there is no device with the ID or the name %q", arg)
		}
		q.Set("continue", page.Continue)
	}
}

// deviceChange is one of the commands that change devices that exist.
type deviceChange struct {
	use, short, done string
	apply            func(context.Context, *apiclient.Client, *api.DeviceInfo) error
}

func patchDevice(ctx context.Context, c *apiclient.Client, d *api.DeviceInfo, update api.DeviceUpdate) error {
	update.UID, update.ResourceVersion = d.UID, d.ResourceVersion
	return c.Do(ctx, http.MethodPatch, "/devices/"+d.ID, nil, update, nil)
}

func newDevicesChangeCmds(o *cliOpts) []*cobra.Command {
	var group, name, owner string
	state := func(to string) func(context.Context, *apiclient.Client, *api.DeviceInfo) error {
		return func(ctx context.Context, c *apiclient.Client, d *api.DeviceInfo) error {
			return patchDevice(ctx, c, d, api.DeviceUpdate{State: &to})
		}
	}
	changes := []deviceChange{
		{"approve", "Approve pending devices", "approved", func(ctx context.Context, c *apiclient.Client, d *api.DeviceInfo) error {
			body := api.DeviceApproval{UID: d.UID}
			for value, field := range map[*string]**string{&group: &body.Group, &name: &body.Name, &owner: &body.Owner} {
				if *value != "" {
					*field = value
				}
			}
			return c.Post(ctx, "/devices/"+d.ID+"/approve", nil, body, nil)
		}},
		{"disable", "Disable devices: they get no answers and keep their record", "disabled", state(string(devicev1.StateDisabled))},
		{"enable", "Enable disabled devices", "enabled", state(string(devicev1.StateActive))},
		{"revoke", "Delete devices; their credentials stop working on every node", "revoked", func(ctx context.Context, c *apiclient.Client, d *api.DeviceInfo) error {
			return c.Delete(ctx, "/devices/"+d.ID, nil)
		}},
		{"move", "Move devices to another client group", "moved", func(ctx context.Context, c *apiclient.Client, d *api.DeviceInfo) error {
			return patchDevice(ctx, c, d, api.DeviceUpdate{Group: &group})
		}},
	}
	out := make([]*cobra.Command, 0, len(changes))
	for _, change := range changes {
		cmd := &cobra.Command{
			Use: change.use + " ID...", Short: change.short, Args: cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if name != "" && len(args) > 1 {
					return errors.New("--name is for one device")
				}
				c, _, err := o.client()
				if err != nil {
					return err
				}
				var errs []error
				for _, arg := range args {
					d, err := findDevice(cmd.Context(), c, arg)
					if err == nil {
						err = change.apply(cmd.Context(), c, d)
					}
					if err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", arg, err))
						continue
					}
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s (%s) %s\n", d.Name, d.ID, change.done)
				}
				return errors.Join(errs...)
			},
		}
		switch change.use {
		case "approve":
			cmd.Flags().StringVar(&group, "group", "", "client group (namespace/name) instead of the one of the token")
			cmd.Flags().StringVar(&name, "name", "", "another name for the device")
			cmd.Flags().StringVar(&owner, "owner", "", "another owner")
		case "move":
			cmd.Flags().StringVar(&group, "group", "", "required: the client group (namespace/name)")
			_ = cmd.MarkFlagRequired("group")
		}
		out = append(out, cmd)
	}
	return out
}

// newDevicesAddCmd is `devices add` and `devices tokens create`: one command under the
// name that a person looks for and under the one of the resource.
func newDevicesAddCmd(o *cliOpts, use, short string) *cobra.Command {
	var group, owner, description, expires, device string
	var uses int
	var approval, replace bool
	cmd := &cobra.Command{
		Use: use, Short: short, Args: cobra.NoArgs,
		Long: short + `.

The link is a secret until it is used up or expires. --device makes a link for a
device that exists: it keeps its name, group and history and uses no further seat of
the license.`,
		Example: `  kudurru devices add --group default/laptops
  kudurru devices add --uses 50 --expires 168h --approval --description "New laptops"
  kudurru devices add --device k3m9x2p7q4wz`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := o.format(); err != nil {
				return err
			}
			c, _, err := o.client()
			if err != nil {
				return err
			}
			// An absent field and an empty one differ: with a device most must be absent.
			body := api.DeviceTokenRequest{Description: description}
			changed := cmd.Flags().Changed
			if changed("group") {
				body.Group = &group
			}
			if changed("owner") {
				body.Owner = &owner
			}
			if changed("uses") || device == "" {
				body.MaxUses = &uses
			}
			if changed("expires") {
				body.ExpiresIn = &expires
			}
			if changed("approval") {
				body.RequireApproval = &approval
			}
			if changed("replace-same-machine") {
				body.ReplaceSameMachine = &replace
			}
			if device != "" {
				d, err := findDevice(cmd.Context(), c, device)
				if err != nil {
					return err
				}
				body.Device = d.ID
			}
			var made api.DeviceTokenCreated
			if err := c.Post(cmd.Context(), "/devices/tokens", nil, body, &made); err != nil {
				return err
			}
			for _, w := range made.Warnings {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+w.Message)
			}
			f, err := o.format()
			if err != nil {
				return err
			}
			if f.Structured() {
				return cli.WriteStructured(cmd.OutOrStdout(), f, made)
			}
			return printEnrollment(cmd.OutOrStdout(), "Enrollment link "+made.ID+" "+tokenLimits(made.DeviceTokenInfo)+":", made.Link, made.Commands)
		},
	}
	f := cmd.Flags()
	f.StringVar(&group, "group", "", "client group (namespace/name) of the devices (default devices.defaultGroup)")
	f.StringVar(&owner, "owner", "", "user name or free text; a user sees the devices with that name")
	f.StringVar(&description, "description", "", "what the link is for")
	f.IntVar(&uses, "uses", 1, "how many devices may use the link; 0: no limit")
	f.StringVar(&expires, "expires", "1h", "how long the link works, or never (needs --uses)")
	f.BoolVar(&approval, "approval", false, "an administrator approves each device before it gets answers")
	f.BoolVar(&replace, "replace-same-machine", false, "remove the old record of a machine that enrolls again (default: on for a link of one use)")
	f.StringVar(&device, "device", "", "enroll this existing device again (ID or name)")
	return cmd
}

func tokenLimits(t api.DeviceTokenInfo) string {
	uses := "for any number of devices"
	switch {
	case t.Device != "":
		uses = "for the device " + t.Device
	case t.MaxUses == 1:
		uses = "for one device"
	case t.MaxUses > 1:
		uses = fmt.Sprintf("for %d devices", t.MaxUses)
	}
	if t.ExpiresAt == nil {
		return uses + ", without an end"
	}
	return uses + ", until " + formatTime(*t.ExpiresAt)
}

// printEnrollment writes a link and what to run with it. Whoever reads this output can
// enroll a device, like whoever reads the dialog of the dashboard.
func printEnrollment(w io.Writer, title, link string, commands api.DeviceCommands) error {
	_, err := fmt.Fprintf(w, `%s
  %s

Install kudurru-agent on the laptop, then run one of these commands there. The
versions for macOS and Windows are previews: they have not been tried on a laptop yet,
so do not use them on a computer that you need every day.

Linux:
  %s
macOS (preview):
  %s
Windows (preview), PowerShell as administrator:
  %s
Windows (preview), installation and enrollment in one step:
  %s
`, title, link, commands.Linux, commands.MacOS, commands.Windows, commands.MSI)
	return err
}

func newDevicesTokensCmd(o *cliOpts) *cobra.Command {
	cmd := &cobra.Command{Use: "tokens", Short: "Manage enrollment links"}
	list := &cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List enrollment links without their secrets", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, _, err := o.client()
			if err != nil {
				return err
			}
			var all api.DeviceTokenList
			if err := c.Get(cmd.Context(), "/devices/tokens", nil, &all); err != nil {
				return err
			}
			return o.render(cmd, all, func(bool) (*cli.Table, error) {
				t := &cli.Table{Headers: []string{"ID", "GROUP", "USES", "EXPIRES", "APPROVAL", "DEVICE", "CREATED BY", "DESCRIPTION"}}
				for _, i := range all.Items {
					limit, expires := "any", "never"
					if i.MaxUses > 0 {
						limit = strconv.Itoa(i.MaxUses)
					}
					if i.ExpiresAt != nil {
						expires = formatTime(*i.ExpiresAt)
					}
					t.Add(i.ID, orDash(i.Group), strconv.Itoa(i.Uses)+"/"+limit, expires, strconv.FormatBool(i.RequireApproval), orDash(i.Device), i.CreatedBy, orDash(i.Description))
				}
				return t, nil
			})
		},
	}
	remove := &cobra.Command{
		Use: "delete ID...", Aliases: []string{"rm"}, Short: "Delete enrollment links; devices that used them stay", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, id := range args {
				if !devicecred.ValidID(id) {
					// It may be the link itself, so it is not repeated here.
					return errors.New("this is not the ID of an enrollment link (see kudurru devices tokens list)")
				}
			}
			c, _, err := o.client()
			if err != nil {
				return err
			}
			for _, id := range args {
				if err := c.Delete(cmd.Context(), "/devices/tokens/"+id, nil); err != nil {
					return fmt.Errorf("%s: %w", id, err)
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "enrollment link %s deleted\n", id)
			}
			return nil
		},
	}
	cmd.AddCommand(list, newDevicesAddCmd(o, "create", "Create an enrollment link (the same as devices add)"), remove)
	return cmd
}

// addFileFlag gives a command an -o that names a file, in place of the global one that
// names a format.
func addFileFlag(cmd *cobra.Command, path *string, usage string) {
	cmd.Flags().StringVarP(path, "output", "o", "", usage)
}

// checkSecretFile refuses a name that cannot be written before anything is asked of the
// server, because a secret is shown only once.
func checkSecretFile(path string) error {
	if slices.Contains(cli.Formats, path) {
		return fmt.Errorf("-o names the file to write here, not the format %q; use ./%s for a file of that name", path, path)
	}
	if path == "" {
		return nil
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s exists already; it is not replaced", path)
	}
	return nil
}

// writeSecretFile writes a new file that only this user can read.
func writeSecretFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the operator names the file
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func newDevicesProfileCmd(o *cliOpts) *cobra.Command {
	cmd := &cobra.Command{Use: "profile", Short: "Set up phones and computers without the agent"}
	var file string
	var request api.DeviceProfileRequest
	create := &cobra.Command{
		Use: "create", Short: "Create a device that uses the DNS over HTTPS client of its system", Args: cobra.NoArgs,
		Long: `Create a device that uses the DNS over HTTPS client of its system. For Apple devices
the output is a configuration profile (.mobileconfig); for Windows it is the address
and the instructions. Both hold the credential of the device and are shown only once.
The endpoint must have a certificate that the system trusts (trust: webpki).`,
		Example: `  kudurru devices profile create --name "Phone of Anna" --platform apple --endpoint away -o anna.mobileconfig`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkSecretFile(file); err != nil {
				return err
			}
			c, _, err := o.client()
			if err != nil {
				return err
			}
			var made api.DeviceProfile
			if err := c.Post(cmd.Context(), "/devices/profiles", nil, request, &made); err != nil {
				return err
			}
			var data []byte
			if made.ContentBase64 != "" {
				if data, err = base64.StdEncoding.DecodeString(made.ContentBase64); err != nil {
					return errors.New("the profile in the answer cannot be read; revoke the device " + made.Device.ID + " and try again")
				}
			} else {
				data = fmt.Appendf(nil, "Template: %s\nAddresses: %s\n\n%s\n", made.Template, strings.Join(made.Addresses, ", "), made.Instructions)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "device %s (%s) created\n", made.Device.Name, made.Device.ID)
			if file == "" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			if err := writeSecretFile(file, data); err != nil {
				return fmt.Errorf("%w; the profile is lost: revoke the device %s and try again", err, made.Device.ID)
			}
			return nil
		},
	}
	f := create.Flags()
	f.StringVar(&request.DisplayName, "name", "", "required: display name of the device")
	f.StringVar(&request.Platform, "platform", "", "required: apple or windows")
	f.StringVar(&request.Endpoint, "endpoint", "", "required: ID of a devices.endpoints entry")
	f.StringVar(&request.Group, "group", "", "client group (namespace/name) (default devices.defaultGroup)")
	f.StringVar(&request.Owner, "owner", "", "user name or free text")
	addFileFlag(create, &file, "write a new file with mode 0600 instead of the standard output")
	for _, name := range []string{"name", "platform", "endpoint"} {
		_ = create.MarkFlagRequired(name)
	}
	cmd.AddCommand(create)
	return cmd
}

func newDevicesRemovalCodeCmd(o *cliOpts) *cobra.Command {
	return &cobra.Command{
		Use: "removal-code ID", Short: "Show the code that lets somebody at the device stop or remove a protected agent", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := o.client()
			if err != nil {
				return err
			}
			d, err := findDevice(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			var code api.DeviceRemovalCode
			if err := c.Get(cmd.Context(), "/devices/"+d.ID+"/removal-code", nil, &code); err != nil {
				return err
			}
			return o.render(cmd, code, func(bool) (*cli.Table, error) {
				t := &cli.Table{Headers: []string{"ID", "NAME", "CODE"}}
				t.Add(d.ID, d.Name, code.Code)
				return t, nil
			})
		},
	}
}

// The IDs that the setup gives to the addresses of a server, as the dialog of the
// dashboard does.
const (
	deviceEndpointHome = "home"
	deviceEndpointAway = "away"
)

// deviceListenerWait bounds the wait for the listener after devices were turned on.
const deviceListenerWait = 15 * time.Second

func newDevicesSetupCmd(o *cliOpts) *cobra.Command {
	var enable, check bool
	var home, away string
	cmd := &cobra.Command{
		Use: "setup", Short: "Show, turn on and check how devices reach this server", Args: cobra.NoArgs,
		Long: `Show how devices reach this server. --enable turns managed devices on and saves the
address of --endpoint; without one the saved addresses stay. --check lets the server
call each saved address as a device would.

--endpoint is the address in your own network, for example https://192.168.1.10:8443,
and --public-endpoint the one for devices that are away. The path /dns-query is added
when it is missing. Other kinds of endpoints are set with
kudurru settings set devices.endpoints=...`,
		Example: `  kudurru devices setup
  kudurru devices setup --enable --endpoint https://192.168.1.10:8443 --check`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := o.format(); err != nil {
				return err
			}
			if !enable && (home != "" || away != "") {
				return errors.New("--endpoint and --public-endpoint need --enable")
			}
			c, _, err := o.client()
			if err != nil {
				return err
			}
			var setup api.DeviceSetup
			if err := c.Get(cmd.Context(), "/devices/setup", nil, &setup); err != nil {
				return err
			}
			if enable {
				if setup, err = enableDevices(cmd, c, setup, home, away); err != nil {
					return err
				}
			}
			out := struct {
				api.DeviceSetup
				Check []api.DeviceCheckResult `json:"check,omitempty"`
			}{DeviceSetup: setup}
			if check {
				var result api.DeviceCheck
				if err := c.Post(cmd.Context(), "/devices/setup/check", nil, nil, &result); err != nil {
					return err
				}
				out.Check = result.Results
			}
			f, err := o.format()
			if err != nil {
				return err
			}
			if f.Structured() {
				err = cli.WriteStructured(cmd.OutOrStdout(), f, out)
			} else {
				err = printDeviceSetup(cmd.OutOrStdout(), setup, out.Check, check)
			}
			if err != nil {
				return err
			}
			for _, r := range out.Check {
				if r.Result != api.DeviceCheckOK && !r.Inconclusive {
					return fmt.Errorf("the address %q does not work: %s", r.ID, r.Result)
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&enable, "enable", false, "turn managed devices on")
	f.StringVar(&home, "endpoint", "", "https address of this server in your network (with --enable)")
	f.StringVar(&away, "public-endpoint", "", "https address of this server from the internet (with --enable)")
	f.BoolVar(&check, "check", false, "let the server call each saved address")
	return cmd
}

// deviceEndpointURL completes the address that a person types.
func deviceEndpointURL(flag, address string) (string, error) {
	u, err := url.Parse(address)
	if err == nil && strings.Trim(u.Path, "/") == "" {
		u.Path = deviceproto.DNSPath
		address = u.String()
	}
	if err := deviceproto.CheckURL(address); err != nil {
		return "", fmt.Errorf("%s: %w", flag, err)
	}
	return address, nil
}

// enableDevices saves the addresses and devices.enabled in one change, and the identity of
// the server with them, so that a new store does not lock every device out
// (dev-docs/device-agent.md 7.6).
func enableDevices(cmd *cobra.Command, c *apiclient.Client, setup api.DeviceSetup, home, away string) (api.DeviceSetup, error) {
	endpoints := slices.Clone(setup.Endpoints)
	for _, e := range []struct{ flag, id, address, scope string }{
		{"--endpoint", deviceEndpointHome, home, string(deviceproto.ScopeLAN)},
		{"--public-endpoint", deviceEndpointAway, away, string(deviceproto.ScopePublic)},
	} {
		if e.address == "" {
			continue
		}
		address, err := deviceEndpointURL(e.flag, e.address)
		if err != nil {
			return setup, err
		}
		entry := api.DeviceEndpointSetting{ID: e.id, DNS: address, Scope: e.scope}
		if i := slices.IndexFunc(endpoints, func(s api.DeviceEndpointSetting) bool { return s.ID == e.id }); i >= 0 {
			endpoints[i] = entry
		} else {
			endpoints = append(endpoints, entry)
		}
	}
	if len(endpoints) == 0 {
		hint := ""
		if len(setup.Candidates) > 0 {
			hint = ", for example " + setup.Candidates[0].DNS
		}
		return setup, errors.New("--endpoint is required: the address at which devices reach this server" + hint)
	}
	change := map[string]any{"enabled": true, "endpoints": endpoints}
	if !setup.InstanceSaved {
		change["instance"] = setup.Instance
	}
	if _, err := patchSettings(cmd, c, "/settings", map[string]any{"devices": change}, ""); err != nil {
		return setup, err
	}
	for end := time.Now().Add(deviceListenerWait); ; {
		var now api.DeviceSetup
		if err := c.Get(cmd.Context(), "/devices/setup", nil, &now); err != nil {
			return setup, err
		}
		if now.Enabled && now.Listener.State != api.DeviceListenerOff || time.Now().After(end) {
			return now, nil
		}
		select {
		case <-cmd.Context().Done():
			return now, cmd.Context().Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func printDeviceSetup(w io.Writer, s api.DeviceSetup, results []api.DeviceCheckResult, checked bool) error {
	p := func(name, format string, values ...any) {
		_, _ = fmt.Fprintf(w, "%-12s "+format+"\n", append([]any{name + ":"}, values...)...)
	}
	state := "off"
	if s.Enabled {
		state = "on"
	}
	p("devices", "%s", state)
	listener := s.Listener.State
	if s.Listener.Address != "" {
		listener += " (" + s.Listener.Address + ")"
	}
	if s.Listener.Error != "" {
		listener += ": " + s.Listener.Error
	}
	p("listener", "%s", listener)
	switch {
	case s.Enrollment.Allowed || s.Enrollment.Limit > 0:
		p("license", "%d of %d devices in use", s.Enrollment.InUse, s.Enrollment.Limit)
	default:
		p("license", "no further devices (%s)", s.Enrollment.Reason)
	}
	p("instance", "%s", orDash(s.Instance))
	for _, pin := range s.Pins {
		p("pin", "%s", pin)
	}
	if !s.Enabled {
		for _, c := range s.Candidates {
			p("suggestion", "%s", c.DNS)
		}
		if len(s.Candidates) == 0 && s.Listener.Address != "" {
			p("suggestion", "the address of the computer that runs kudurru, for example https://192.168.1.10:8443")
		}
	}
	if s.Outside.LastSeen != nil {
		through := ""
		if s.Outside.Endpoint != "" {
			through = " through " + s.Outside.Endpoint
		}
		p("outside", "%s%s", formatTime(*s.Outside.LastSeen), through)
	}
	if s.Bundle != "" {
		p("link", "%s (for everybody who can sign in; it holds no secret)", s.Bundle)
	}
	for _, warning := range s.Warnings {
		p("warning", "%s", warning.Message)
	}
	if len(s.Endpoints) == 0 {
		return nil
	}
	t := &cli.Table{Headers: []string{"ENDPOINT", "DNS", "SCOPE", "TRUST"}}
	if checked {
		t.Headers = append(t.Headers, "CHECK")
	}
	for _, e := range s.Endpoints {
		row := []string{e.ID, e.DNS, e.Scope, firstNonEmpty(e.Trust, config.DeviceTrustAuto)}
		if checked {
			row = append(row, checkText(results, e.ID))
		}
		t.Add(row...)
	}
	_, _ = fmt.Fprintln(w)
	return t.Write(w)
}

func checkText(results []api.DeviceCheckResult, id string) string {
	i := slices.IndexFunc(results, func(r api.DeviceCheckResult) bool { return r.ID == id })
	if i < 0 {
		return "-"
	}
	text := results[i].Result
	if results[i].Inconclusive {
		text += " from here"
	}
	if results[i].Hint != "" {
		text += ". " + results[i].Hint
	}
	return text
}

// provisionOptions are the flags of `devices provision`.
type provisionOptions struct {
	offline                                   bool
	name, displayName, owner, group, platform string
	instance, trust, scope                    string
	keyFile, previousFile, file               string
	endpoints                                 []string
}

func newDevicesProvisionCmd(o *cliOpts) *cobra.Command {
	var p provisionOptions
	cmd := &cobra.Command{
		Use: "provision", Short: "Make a device for nodes whose objects come from files, without a server", Args: cobra.NoArgs,
		Long: `Make a device for the nodes of a static cluster, which take no enrollment. The command
talks to no server. It writes a Device document with the digest of a new credential
for the objects.d directory of every node, and prints a link that holds the
credential itself.

--instance is devices.instance of the nodes, and the --endpoint addresses are those of
their devices.endpoints. The encryption key file is read only to compute the pin by
which the agent recognizes the nodes; the key goes nowhere else.`,
		Example: `  kudurru devices provision --offline --name anna-laptop --group default/laptops \
    --instance 6f1d2c3a-8b4e-4f7a-9c21-5de0a7b3c914 --endpoint https://192.168.1.10:8443 \
    --encryption-key-file /etc/kudurru/encryption.key -o anna-laptop.yaml`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !p.offline {
				return errors.New("--offline is required: this command makes a device for nodes that read files; with the SQLite or Kubernetes store use kudurru devices add")
			}
			if err := checkSecretFile(p.file); err != nil {
				return err
			}
			document, bundle, err := p.make(o.now())
			if err != nil {
				return err
			}
			if err := writeSecretFile(p.file, document); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s written; copy it into objects.d of every node\n", p.file)
			return printEnrollment(cmd.OutOrStdout(), "Link with the credential of "+p.name+"; it is shown only here and works as long as the document is in place:",
				deviceproto.Link(bundle), devices.Commands(version.Get().Version, bundle))
		},
	}
	f := cmd.Flags()
	f.BoolVar(&p.offline, "offline", false, "required: acknowledge that no server is asked")
	f.StringVar(&p.name, "name", "", "required: unique name of lower-case letters, digits and hyphens")
	f.StringVar(&p.displayName, "display-name", "", "name for people")
	f.StringVar(&p.owner, "owner", "", "user name or free text")
	f.StringVar(&p.group, "group", "", "required: client group (namespace/name)")
	f.StringVar(&p.platform, "platform", devicev1.PlatformOther, "macos, windows, linux or other")
	f.StringVar(&p.instance, "instance", "", "required: devices.instance of the nodes")
	f.StringArrayVar(&p.endpoints, "endpoint", nil, "required: https address of a node (repeatable, in the order to try)")
	f.StringVar(&p.trust, "trust", config.DeviceTrustAuto, "how the agent recognizes the addresses: auto or pin (the key), webpki (a public certificate)")
	f.StringVar(&p.scope, "scope", "", "lan or public: from where the addresses are reached (default lan for a private IP address, else public)")
	f.StringVar(&p.keyFile, "encryption-key-file", "", "file with the encryption key of the nodes, to compute the pin")
	f.StringVar(&p.previousFile, "previous-key-file", "", "file with the previous encryption key while the nodes change it")
	addFileFlag(cmd, &p.file, "required: new file for the Device document (mode 0600)")
	for _, name := range []string{"name", "group", "instance", "endpoint", "output"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

// make returns the document for the nodes and the content of the link.
func (p *provisionOptions) make(now time.Time) (document []byte, bundle string, err error) {
	if !devicev1.ValidGroup(p.group) {
		return nil, "", errors.New("--group: use namespace/name of a client group")
	}
	endpoints, err := p.resolve()
	if err != nil {
		return nil, "", err
	}
	var pins []string
	if slices.ContainsFunc(endpoints, func(e deviceproto.Endpoint) bool { return e.Trust == deviceproto.TrustPin }) {
		if pins, err = p.pins(); err != nil {
			return nil, "", err
		}
	}
	wire, id := devicecred.Generate(devicecred.FormHeader)
	b := deviceproto.NewBundle(p.instance, pins, endpoints)
	b.Credential = wire
	if bundle, err = b.Encode(); err != nil {
		// The error names a field and holds no secret.
		return nil, "", fmt.Errorf("--instance or --endpoint: %w", err)
	}
	created := metav1.NewTime(now.UTC().Truncate(time.Second))
	d := &devicev1.Device{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: devicev1.KindDevice},
		ObjectMeta: metav1.ObjectMeta{Name: id},
		Spec: devicev1.DeviceSpec{
			Name: p.name, DisplayName: p.displayName, Owner: p.owner, Group: p.group, State: devicev1.StateActive,
			Kind: devicev1.DeviceKindAgent, Platform: p.platform, EnrolledAt: created, EnrolledVia: devicev1.ViaFile,
			Credentials: []devicev1.DeviceCredential{{ID: id, Form: devicev1.FormHeader, SHA256: devicecred.Hash(wire), CreatedAt: created}},
		},
	}
	if err := d.Validate(); err != nil {
		return nil, "", err
	}
	if document, err = yaml.Marshal(d); err != nil {
		return nil, "", err
	}
	return append([]byte("# Made by kudurru devices provision. It holds the digest of a credential, not the credential.\n"), document...), bundle, nil
}

// resolve checks the addresses with the rules of the settings and fills in what the nodes
// fill in.
func (p *provisionOptions) resolve() ([]deviceproto.Endpoint, error) {
	cfg, err := config.Load("", nil)
	if err != nil {
		return nil, err
	}
	for i, address := range p.endpoints {
		full, err := deviceEndpointURL("--endpoint", address)
		if err != nil {
			return nil, err
		}
		e := config.DeviceEndpoint{ID: "node-" + strconv.Itoa(i+1), DNS: full, Trust: p.trust, Scope: p.scope}
		if e.Scope == "" {
			e.Scope = scopeOf(full)
		}
		cfg.Devices.Endpoints = append(cfg.Devices.Endpoints, e)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg.DeviceEndpoints(), nil
}

// scopeOf is the scope of an address when the operator names none: a private IP address
// is reached only from its own network.
func scopeOf(address string) string {
	if u, err := url.Parse(address); err == nil {
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
			return string(deviceproto.ScopeLAN)
		}
	}
	return string(deviceproto.ScopePublic)
}

func (p *provisionOptions) pins() ([]string, error) {
	if p.keyFile == "" {
		return nil, errors.New("--encryption-key-file is required: the agent recognizes these addresses by the key of the nodes (or use --trust webpki)")
	}
	read := func(flag, path string) ([]byte, error) {
		if path == "" {
			return nil, nil
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the file
		if err != nil {
			return nil, fmt.Errorf("%s: %w", flag, err)
		}
		defer clear(data)
		key, err := session.ParseKey(string(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", flag, err)
		}
		return key, nil
	}
	key, err := read("--encryption-key-file", p.keyFile)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	previous, err := read("--previous-key-file", p.previousFile)
	if err != nil {
		return nil, err
	}
	defer clear(previous)
	return devicetls.Pins(key, previous)
}
