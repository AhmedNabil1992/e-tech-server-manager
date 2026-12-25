// Package selfupdate replaces a running gate or agent container with a newer image.
//
// A container cannot recreate itself, and the images have no shell or docker CLI, so
// the update goes through the Docker Engine API in two steps:
//
//  1. The running gate pulls the newer image, then starts a short-lived helper
//     container from it (Launch).
//  2. The helper (Run, the "update-helper" command) stops the gate, creates it again
//     with the same settings on the new image, and waits for it to report healthy.
//     If it does not, the helper removes it and starts the old container again.
//
// The helper's exit code and log are its result: the gate that comes up afterwards,
// new or restored, reads them (Collect) and removes the helper.
package selfupdate

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"servergate/internal/docker"
)

const (
	// HelperCommand is the subcommand both binaries run the helper with.
	HelperCommand = "update-helper"
	// LabelHelper marks a helper container; its value is the container it updates.
	LabelHelper = "mg-server-gate.updater"
	// PreviousTag names the running image while an update is pending. With Docker's
	// containerd image store an image whose tag moved to a newer pull is forgotten at
	// once, and the helper needs the old image's settings to tell them from the
	// container's own.
	PreviousTag = "mg-previous"
	// helperSocket is where the helper sees the Docker socket.
	helperSocket = "/var/run/docker.sock"
)

// Launch starts the helper that moves target onto imageID. ref is the image name the
// new container should show (its GATE_IMAGE), socketSource the Docker socket's path
// on the host.
func Launch(ctx context.Context, dc *docker.Client, target *docker.ContainerJSON, imageID, ref, socketSource string) (string, error) {
	name := strings.TrimPrefix(target.Name, "/")
	body := map[string]any{
		"Image":  imageID,
		"Cmd":    []string{HelperCommand, "-target", name, "-image", ref},
		"Labels": map[string]string{LabelHelper: name},
		// The image's health check asks the gate's port, which the helper has not got.
		"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		"HostConfig": map[string]any{
			"Binds":          []string{socketSource + ":" + helperSocket},
			"NetworkMode":    "none",
			"ReadonlyRootfs": true,
			"CapDrop":        []string{"ALL"},
			"SecurityOpt":    []string{"no-new-privileges:true"},
			"LogConfig":      map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "1m"}},
		},
	}
	id, err := dc.Create(ctx, fmt.Sprintf("%s-updater-%d", name, time.Now().Unix()), body)
	if err != nil {
		return "", fmt.Errorf("creating the update helper: %w", err)
	}
	if err := dc.Action(ctx, id, "start"); err != nil {
		_ = dc.ForceRemove(context.WithoutCancel(ctx), id)
		return "", fmt.Errorf("starting the update helper: %w", err)
	}
	return id, nil
}

// Result is what the last helper reported.
type Result struct {
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
	Log     string    `json:"log,omitempty"`
	At      time.Time `json:"at,omitzero"`
}

// Collect waits for the helpers that worked on container name to finish, removes them
// and returns the newest one's result (nil when there was none).
func Collect(ctx context.Context, dc *docker.Client, name string) (*Result, error) {
	var last *Result
	var lastAt time.Time
	deadline := time.Now().Add(5 * time.Minute)
	for {
		list, err := dc.ContainersWithLabel(ctx, LabelHelper, name)
		if err != nil {
			return nil, err
		}
		running := false
		for _, c := range list {
			if c.State == "running" || c.State == "created" || c.State == "restarting" {
				if time.Now().Before(deadline) {
					running = true
					continue
				}
			}
			r := ReadResult(ctx, dc, c.ID)
			if last == nil || r.At.After(lastAt) {
				last, lastAt = r, r.At
			}
			_ = dc.ForceRemove(ctx, c.ID)
		}
		if !running {
			return last, nil
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// ReadResult reads a finished helper's outcome from its exit code and log.
func ReadResult(ctx context.Context, dc *docker.Client, id string) *Result {
	r := &Result{Message: "the update helper ended without a result"}
	info, err := dc.Inspect(ctx, id)
	if err != nil {
		return r
	}
	r.OK = !info.State.Running && info.State.ExitCode == 0
	if t, err := time.Parse(time.RFC3339Nano, info.State.FinishedAt); err == nil && t.Year() > 2000 {
		r.At = t
	}
	if rc, err := dc.Logs(ctx, id, 60, false, false); err == nil {
		b, _ := io.ReadAll(io.LimitReader(rc, 64<<10))
		rc.Close()
		r.Log = strings.TrimSpace(string(b))
	}
	// The helper's last line says how it ended.
	if lines := strings.Split(r.Log, "\n"); r.Log != "" {
		r.Message = stripLogTime(lines[len(lines)-1])
	}
	return r
}

// stripLogTime drops the "2006/01/02 15:04:05 " prefix the log package writes.
func stripLogTime(s string) string {
	if len(s) > 20 && s[4] == '/' && s[7] == '/' && s[10] == ' ' && s[13] == ':' {
		return s[20:]
	}
	return s
}

// ---- the helper -----------------------------------------------------------------------

// Run is the update-helper command.
func Run(args []string) int {
	fs := flag.NewFlagSet(HelperCommand, flag.ContinueOnError)
	target := fs.String("target", "", "name of the container to update")
	image := fs.String("image", "", "image the new container runs")
	if err := fs.Parse(args); err != nil || *target == "" || *image == "" {
		fmt.Fprintln(os.Stderr, "usage: update-helper -target <container> -image <image>")
		return 2
	}
	log.SetFlags(log.LstdFlags)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	dc := docker.New(helperSocket)
	if err := Recreate(ctx, dc, *target, *image, 2*time.Minute); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

type inspected struct {
	ID              string         `json:"Id"`
	Name            string         `json:"Name"`
	Image           string         `json:"Image"`
	Config          map[string]any `json:"Config"`
	HostConfig      map[string]any `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]endpoint `json:"Networks"`
	} `json:"NetworkSettings"`
}

type endpoint struct {
	Aliases    []string       `json:"Aliases"`
	IPAMConfig map[string]any `json:"IPAMConfig"`
	Links      []string       `json:"Links"`
	DriverOpts map[string]any `json:"DriverOpts"`
}

// Recreate replaces container target with one running image, keeping its settings.
// The old container is kept, stopped and renamed, until the new one is healthy; on any
// failure the new one is removed and the old one started again.
func Recreate(ctx context.Context, dc *docker.Client, target, image string, healthWait time.Duration) error {
	var old inspected
	if err := dc.Do(ctx, "GET", "/containers/"+target+"/json", nil, &old); err != nil {
		return fmt.Errorf("update failed: cannot inspect %s: %w", target, err)
	}
	name := strings.TrimPrefix(old.Name, "/")
	var oldImage struct {
		Config map[string]any `json:"Config"`
	}
	if err := dc.Do(ctx, "GET", "/images/"+old.Image+"/json", nil, &oldImage); err != nil {
		log.Printf("the old image is gone (%v): its entrypoint, command and health check are left to the new image", err)
	}
	body := BuildConfig(old.Config, oldImage.Config, image, old.ID)
	body["HostConfig"] = old.HostConfig
	primary, _ := old.HostConfig["NetworkMode"].(string)
	var extra []string
	if ep, ok := old.NetworkSettings.Networks[primary]; ok {
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{primary: endpointConfig(primary, ep, old.ID)}}
	}
	if !strings.HasPrefix(primary, "container:") {
		for n := range old.NetworkSettings.Networks {
			if n != primary {
				extra = append(extra, n)
			}
		}
	}
	slices.Sort(extra)

	log.Printf("updating %s to %s", name, image)
	if err := dc.Action(ctx, old.ID, "stop"); err != nil {
		return fmt.Errorf("update failed: cannot stop %s: %w", name, err)
	}
	backup := name + "-previous"
	if other, err := dc.Inspect(ctx, backup); err == nil && other.ID != old.ID {
		_ = dc.ForceRemove(ctx, other.ID) // left over from an update that was cut off
	}
	if err := dc.Rename(ctx, old.ID, backup); err != nil {
		_ = dc.Action(ctx, old.ID, "start")
		return fmt.Errorf("update failed: cannot rename %s: %w; it was started again", name, err)
	}

	newID, err := dc.Create(ctx, name, body)
	if err == nil {
		for _, n := range extra {
			ep := endpointConfig(n, old.NetworkSettings.Networks[n], old.ID)
			if err = dc.Do(ctx, "POST", "/networks/"+n+"/connect", map[string]any{"Container": newID, "EndpointConfig": ep}, nil); err != nil {
				err = fmt.Errorf("joining network %s: %w", n, err)
				break
			}
		}
	}
	if err == nil {
		err = dc.Action(ctx, newID, "start")
	}
	if err == nil {
		err = waitHealthy(ctx, dc, newID, healthWait)
	}
	if err != nil {
		rerr := rollback(context.WithoutCancel(ctx), dc, old.ID, newID, name)
		if rerr != nil {
			return fmt.Errorf("update failed: %v; putting the previous version back also failed: %v", err, rerr)
		}
		return fmt.Errorf("update failed: %v; the previous version is running again", err)
	}
	if err := dc.ForceRemove(ctx, old.ID); err != nil {
		log.Printf("could not remove the previous container %s: %v", backup, err)
	}
	_ = dc.Untag(ctx, docker.Repo(image)+":"+PreviousTag)
	log.Printf("updated %s to %s", name, image)
	return nil
}

func rollback(ctx context.Context, dc *docker.Client, oldID, newID, name string) error {
	if newID != "" {
		if rc, err := dc.Logs(ctx, newID, 30, false, false); err == nil {
			b, _ := io.ReadAll(io.LimitReader(rc, 32<<10))
			rc.Close()
			if s := strings.TrimSpace(string(b)); s != "" {
				log.Printf("the new version's last log lines:\n%s", s)
			}
		}
		if err := dc.ForceRemove(ctx, newID); err != nil {
			return fmt.Errorf("removing the new container: %w", err)
		}
	}
	if err := dc.Rename(ctx, oldID, name); err != nil {
		return fmt.Errorf("renaming the previous container back: %w", err)
	}
	return dc.Action(ctx, oldID, "start")
}

// waitHealthy waits until the container reports healthy, or, without a health
// check, has kept running for 15 seconds.
func waitHealthy(ctx context.Context, dc *docker.Client, id string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	var runningSince time.Time
	for {
		c, err := dc.Inspect(ctx, id)
		if err != nil {
			return err
		}
		switch {
		case !c.State.Running && !c.State.Restarting:
			return fmt.Errorf("the new version stopped with exit code %d", c.State.ExitCode)
		case c.State.Restarting:
			return errors.New("the new version keeps restarting")
		case c.State.Health != nil && c.State.Health.Status == "healthy":
			return nil
		case c.State.Health != nil && c.State.Health.Status == "unhealthy":
			return errors.New("the new version reports unhealthy")
		case c.State.Health == nil:
			if runningSince.IsZero() {
				runningSince = time.Now()
			} else if time.Since(runningSince) >= 15*time.Second {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the new version did not report healthy within %s", limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// imageDefaults are the container settings an image provides. A container created
// without them takes the new image's values.
var imageDefaults = []string{"Entrypoint", "Cmd", "WorkingDir", "Healthcheck", "User", "StopSignal",
	"ExposedPorts", "Volumes", "OnBuild", "Shell", "ArgsEscaped"}

// BuildConfig turns an inspected container's Config into a create body for image:
// whatever the container only inherited from its old image is dropped, so the new
// image's defaults apply, and everything set for the container (environment, labels,
// command overrides) is kept.
//
// Without the old image to compare with (oldImage nil), the image defaults (entrypoint,
// command, health check, ...) are all left to the new image: the compose files never
// set them, and keeping them would pin the old image's values for good.
func BuildConfig(cur, oldImage map[string]any, image, oldID string) map[string]any {
	out := make(map[string]any, len(cur)+3)
	for k, v := range cur {
		out[k] = v
	}
	out["Image"] = image
	// Docker sets the hostname to the short container ID; the new container gets its own.
	if h, _ := out["Hostname"].(string); h != "" && strings.HasPrefix(oldID, h) {
		delete(out, "Hostname")
	}
	// Image metadata labels always describe the image, never the container: drop them
	// even when an earlier update had to keep them, so the new image's apply.
	if labels, ok := out["Labels"].(map[string]any); ok {
		keep := map[string]any{}
		for k, v := range labels {
			if !strings.HasPrefix(k, "org.opencontainers.image.") {
				keep[k] = v
			}
		}
		out["Labels"] = keep
	}
	for _, k := range imageDefaults {
		if v, ok := out[k]; ok && (oldImage == nil || v == nil || reflect.DeepEqual(v, oldImage[k])) {
			delete(out, k)
		}
	}
	if oldImage == nil {
		return out
	}
	if env, ok := out["Env"].([]any); ok {
		inherited := map[string]bool{}
		if ie, ok := oldImage["Env"].([]any); ok {
			for _, e := range ie {
				if s, ok := e.(string); ok {
					inherited[s] = true
				}
			}
		}
		var keep []any
		for _, e := range env {
			if s, ok := e.(string); !ok || !inherited[s] {
				keep = append(keep, e)
			}
		}
		out["Env"] = keep
	}
	if labels, ok := out["Labels"].(map[string]any); ok {
		il, _ := oldImage["Labels"].(map[string]any)
		keep := map[string]any{}
		for k, v := range labels {
			if iv, ok := il[k]; !ok || iv != v {
				keep[k] = v
			}
		}
		out["Labels"] = keep
	}
	return out
}

// endpointConfig carries a network's aliases and fixed addresses over to the new
// container, without the old container's short ID, which Docker adds as an alias.
func endpointConfig(network string, ep endpoint, oldID string) map[string]any {
	out := map[string]any{}
	switch network {
	case "bridge", "host", "none", "default":
		return out // aliases only work on user-defined networks
	}
	var aliases []string
	for _, a := range ep.Aliases {
		if a != "" && !strings.HasPrefix(oldID, a) {
			aliases = append(aliases, a)
		}
	}
	if len(aliases) > 0 {
		out["Aliases"] = aliases
	}
	if len(ep.IPAMConfig) > 0 {
		out["IPAMConfig"] = ep.IPAMConfig
	}
	if len(ep.Links) > 0 {
		out["Links"] = ep.Links
	}
	if len(ep.DriverOpts) > 0 {
		out["DriverOpts"] = ep.DriverOpts
	}
	return out
}
