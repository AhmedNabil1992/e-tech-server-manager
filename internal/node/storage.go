package node

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"servergate/internal/docker"
	"servergate/internal/httpx"
)

// Where the space on a server goes, and cleaning up what nothing uses.

type ctrStorage struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Image    string     `json:"image"`
	Project  string     `json:"project,omitempty"`
	Writable int64      `json:"writable"`  // the container's own layer
	ImageSz  int64      `json:"imageSize"` // shared with every container of the same image
	Shared   bool       `json:"imageShared,omitempty"`
	Logs     int64      `json:"logs"` // -1 when the log file cannot be read
	Volumes  []volUsage `json:"volumes"`
	VolSize  int64      `json:"volumeSize"`
	Binds    []string   `json:"binds,omitempty"` // host folders, sized by the folder scan
	Own      int64      `json:"own"`             // writable + logs + volumes
	Self     bool       `json:"self,omitempty"`
}

type volUsage struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type imgStorage struct {
	ID         string   `json:"id"`
	Tags       []string `json:"tags"`
	Size       int64    `json:"size"`
	Shared     int64    `json:"shared"`
	Containers int64    `json:"containers"`
	Created    int64    `json:"created"`
}

type volStorage struct {
	Name    string   `json:"name"`
	Size    int64    `json:"size"`
	Refs    int64    `json:"refs"`
	Project string   `json:"project,omitempty"`
	Created string   `json:"created,omitempty"`
	Users   []string `json:"users,omitempty"` // containers that mount it
}

// getStorage breaks Docker's disk use down by container, image and volume, and says
// what a cleanup would remove.
func (s *Node) getStorage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	df, err := s.dc.DiskUsage(ctx)
	if err != nil {
		httpx.WriteFail(w, err)
		return
	}
	logs := s.logSizes(ctx, df.Containers)

	vols := map[string]*volStorage{}
	volList := []*volStorage{}
	for _, v := range df.Volumes {
		vs := &volStorage{Name: v.Name, Size: v.UsageData.Size, Refs: v.UsageData.RefCount,
			Project: v.Labels["com.docker.compose.project"], Created: v.CreatedAt}
		vols[v.Name] = vs
		volList = append(volList, vs)
	}
	imgCount := map[string]int64{}
	for _, c := range df.Containers {
		imgCount[c.ImageID]++
	}

	ctrs := []ctrStorage{}
	for _, c := range df.Containers {
		if c.Labels[docker.LabelDeploy] != "" {
			continue
		}
		cs := ctrStorage{ID: c.ID, Name: c.Name(), State: c.State, Image: c.Image,
			Project: c.Labels["com.docker.compose.project"], Writable: max(c.SizeRw, 0),
			ImageSz: max(c.SizeRootFs-c.SizeRw, 0), Shared: imgCount[c.ImageID] > 1,
			Logs: -1, Volumes: []volUsage{}, Self: s.isSelf(c.ID, c.Name())}
		if n, ok := logs[c.ID]; ok {
			cs.Logs = n
		}
		for _, m := range c.Mounts {
			switch m.Type {
			case "volume":
				v := vols[m.Name]
				sz := int64(-1)
				if v != nil {
					sz = v.Size
					v.Users = append(v.Users, cs.Name)
				}
				cs.Volumes = append(cs.Volumes, volUsage{m.Name, sz})
				cs.VolSize += max(sz, 0)
			case "bind":
				cs.Binds = append(cs.Binds, m.Source)
			}
		}
		cs.Own = cs.Writable + max(cs.Logs, 0) + cs.VolSize
		ctrs = append(ctrs, cs)
	}
	sort.Slice(ctrs, func(i, j int) bool { return ctrs[i].Own+ctrs[i].ImageSz > ctrs[j].Own+ctrs[j].ImageSz })

	imgs := []imgStorage{}
	var imgTotal, unusedSize int64
	unusedImgs := 0
	for _, im := range df.Images {
		imgs = append(imgs, imgStorage{ID: im.ID, Tags: im.RepoTags, Size: im.Size, Shared: im.SharedSize,
			Containers: im.Containers, Created: im.Created})
		imgTotal += im.Size
		if im.Containers == 0 {
			unusedImgs++
			// Layers shared with images still in use stay, so count only its own.
			own := im.Size
			if im.SharedSize > 0 {
				own -= im.SharedSize
			}
			unusedSize += max(own, 0)
		}
	}
	sort.Slice(imgs, func(i, j int) bool { return imgs[i].Size > imgs[j].Size })

	var volTotal, unusedVolSize int64
	unusedVols := []*volStorage{}
	for _, v := range volList {
		volTotal += max(v.Size, 0)
		if v.Refs == 0 {
			unusedVols = append(unusedVols, v)
			unusedVolSize += max(v.Size, 0)
		}
	}
	sort.Slice(volList, func(i, j int) bool { return volList[i].Size > volList[j].Size })
	sort.Slice(unusedVols, func(i, j int) bool { return unusedVols[i].Size > unusedVols[j].Size })

	var cache, cacheFree, rw, logTotal int64
	for _, b := range df.BuildCache {
		cache += b.Size
		if !b.InUse {
			cacheFree += b.Size
		}
	}
	for _, c := range ctrs {
		rw += c.Writable
		logTotal += max(c.Logs, 0)
	}
	host := s.col.Latest()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"disk":       map[string]any{"total": host.DiskTotal, "used": host.DiskUsed},
		"totals":     map[string]any{"images": df.LayersSize, "volumes": volTotal, "containers": rw, "logs": logTotal, "buildCache": cache},
		"containers": ctrs, "images": imgs, "volumes": volList,
		"cleanup": map[string]any{
			"images": unusedImgs, "imagesSize": unusedSize,
			"volumes": unusedVols, "volumesSize": unusedVolSize,
			"buildCache": cacheFree,
		},
	})
}

// logSizes reads the size of each container's log, rotated files included, through
// the host's root mount: the json-file driver names its file, the local driver keeps
// its files in the container's folder under Docker's root.
func (s *Node) logSizes(ctx context.Context, list []docker.DFContainer) map[string]int64 {
	out := map[string]int64{}
	if s.cfg.HostRoot == "" {
		return out
	}
	rootDir, err := s.dc.RootDir(ctx)
	if err != nil || rootDir == "" {
		rootDir = "/var/lib/docker"
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, c := range list {
		wg.Add(1)
		sem <- struct{}{}
		go func(id string) {
			defer func() { <-sem; wg.Done() }()
			info, err := s.dc.Inspect(ctx, id)
			if err != nil {
				return
			}
			pattern := filepath.Join(s.cfg.HostRoot, info.LogPath) + "*"
			if info.LogPath == "" {
				pattern = filepath.Join(s.cfg.HostRoot, rootDir, "containers", info.ID, "local-logs", "container.log*")
			}
			files, _ := filepath.Glob(pattern)
			var n int64
			for _, f := range files {
				if st, err := os.Stat(f); err == nil {
					n += st.Size()
				}
			}
			if len(files) == 0 {
				return
			}
			mu.Lock()
			out[id] = n
			mu.Unlock()
		}(c.ID)
	}
	wg.Wait()
	return out
}

var volNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

// postCleanup removes unused images, the volumes the user picked from the unused list,
// and idle build cache. Nothing a container uses (stopped ones included) is touched.
func (s *Node) postCleanup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Images     bool     `json:"images"`
		BuildCache bool     `json:"buildCache"`
		Volumes    []string `json:"volumes"`
	}
	if err := httpx.ReadJSON(r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, v := range in.Volumes {
		if !volNameRe.MatchString(v) {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid volume name")
			return
		}
	}
	if !in.Images && !in.BuildCache && len(in.Volumes) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, "pick something to clean up")
		return
	}
	if in.Images {
		s.upd.mu.Lock()
		st := s.upd.state
		s.upd.mu.Unlock()
		if st == updChecking || st == updRestarting {
			// The update keeps the running image under a spare tag it still needs.
			httpx.WriteErr(w, http.StatusConflict, "an update of this server is in progress: clean up images once it has finished")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	type result struct {
		Reclaimed  uint64   `json:"reclaimed"`
		Images     uint64   `json:"images"`
		BuildCache uint64   `json:"buildCache"`
		Volumes    []string `json:"volumes"`
		VolumesSz  uint64   `json:"volumesSize"`
		Errors     []string `json:"errors"`
	}
	res := result{Volumes: []string{}, Errors: []string{}}

	// Volumes first: removing one can never make an image unused, and the list was
	// checked by a person, so check again that each is still unused right now.
	if len(in.Volumes) > 0 {
		df, err := s.dc.DiskUsage(ctx)
		if err != nil {
			httpx.WriteFail(w, err)
			return
		}
		now := map[string]docker.DFVolume{}
		for _, v := range df.Volumes {
			now[v.Name] = v
		}
		for _, name := range in.Volumes {
			v, ok := now[name]
			switch {
			case !ok:
				continue // already gone
			case v.UsageData.RefCount != 0:
				res.Errors = append(res.Errors, fmt.Sprintf("volume %s: a container uses it now, kept", name))
				continue
			}
			if err := s.dc.RemoveVolume(ctx, name); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("volume %s: %v", name, err))
				continue
			}
			res.Volumes = append(res.Volumes, name)
			if v.UsageData.Size > 0 {
				res.VolumesSz += uint64(v.UsageData.Size)
			}
		}
	}
	if in.Images {
		if n, err := s.dc.PruneUnusedImages(ctx); err != nil {
			res.Errors = append(res.Errors, "images: "+err.Error())
		} else {
			res.Images = n
		}
	}
	if in.BuildCache {
		if n, err := s.dc.PruneBuildCache(ctx); err != nil {
			res.Errors = append(res.Errors, "build cache: "+err.Error())
		} else {
			res.BuildCache = n
		}
	}
	res.Reclaimed = res.Images + res.BuildCache + res.VolumesSz
	httpx.WriteJSON(w, http.StatusOK, res)
}

// ---- host folders -----------------------------------------------------------------

var scanMu sync.Mutex

// getFolders sizes the host's folders two levels deep, like `du -x -d2 /`.
func (s *Node) getFolders(w http.ResponseWriter, r *http.Request) {
	if s.cfg.HostRoot == "" {
		httpx.WriteErr(w, http.StatusNotImplemented, "the host's root is not mounted in this container")
		return
	}
	if !scanMu.TryLock() {
		httpx.WriteErr(w, http.StatusConflict, "a folder scan is already running on this server")
		return
	}
	defer scanMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := scanFolders(ctx, s.cfg.HostRoot, dockerDirs)
	if err != nil {
		httpx.WriteFail(w, err)
		return
	}
	host := s.col.Latest()
	res.DiskTotal, res.DiskUsed = host.DiskTotal, host.DiskUsed
	httpx.WriteJSON(w, http.StatusOK, res)
}

// dockerDirs hold Docker's own data, which the storage view already breaks down.
var dockerDirs = []string{"var/lib/docker", "var/lib/containerd"}

type folder struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Partial  bool      `json:"partial,omitempty"` // some of it could not be read
	Children []*folder `json:"children,omitempty"`
}

type folderScan struct {
	Folders   []*folder `json:"folders"`
	Skipped   []string  `json:"skipped"`
	TimedOut  bool      `json:"timedOut,omitempty"`
	Seconds   float64   `json:"seconds"`
	DiskTotal uint64    `json:"diskTotal"`
	DiskUsed  uint64    `json:"diskUsed"`
}

// scanFolders walks root without leaving its filesystem and sums file sizes into the
// top-level folders and their children. It stops early, with what it has, when ctx ends.
func scanFolders(ctx context.Context, root string, skip []string) (*folderScan, error) {
	start := time.Now()
	rootDev, ok := devOf(root)
	if !ok {
		return nil, fmt.Errorf("cannot read %s", root)
	}
	skipSet := map[string]bool{}
	for _, p := range skip {
		skipSet[p] = true
	}
	top := map[string]*folder{}
	child := map[string]*folder{}
	get := func(rel string) (*folder, *folder) {
		parts := strings.SplitN(rel, "/", 3)
		t := top[parts[0]]
		if t == nil {
			t = &folder{Path: "/" + parts[0]}
			top[parts[0]] = t
		}
		if len(parts) < 2 {
			return t, nil
		}
		k := parts[0] + "/" + parts[1]
		c := child[k]
		if c == nil {
			c = &folder{Path: "/" + k}
			child[k] = c
			t.Children = append(t.Children, c)
		}
		return t, c
	}
	add := func(rel string, n int64, partial bool) {
		t, c := get(rel)
		t.Size += n
		t.Partial = t.Partial || partial
		if c != nil {
			c.Size += n
			c.Partial = c.Partial || partial
		}
	}

	res := &folderScan{Skipped: []string{}}
	for _, p := range skip {
		res.Skipped = append(res.Skipped, "/"+p)
	}
	stack := []string{""}
	n := 0
	for len(stack) > 0 {
		if n++; n%256 == 0 && ctx.Err() != nil {
			res.TimedOut = true
			break
		}
		rel := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(filepath.Join(root, rel))
		if err != nil {
			if rel != "" {
				add(rel, 0, true)
			}
			continue
		}
		for _, e := range entries {
			crel := e.Name()
			if rel != "" {
				crel = rel + "/" + e.Name()
			}
			if skipSet[crel] {
				continue
			}
			info, err := e.Info()
			if err != nil {
				add(crel, 0, true)
				continue
			}
			if info.IsDir() {
				if dev, ok := statDev(info); ok && dev != rootDev {
					continue // another filesystem: /proc, /sys, a mounted disk
				}
				add(crel, 0, false)
				stack = append(stack, crel)
				continue
			}
			add(crel, diskSize(info), false)
		}
	}
	for _, t := range top {
		if t.Size == 0 && !t.Partial {
			continue
		}
		sort.Slice(t.Children, func(i, j int) bool { return t.Children[i].Size > t.Children[j].Size })
		kids := t.Children[:0]
		for _, c := range t.Children {
			if c.Size > 0 || c.Partial {
				kids = append(kids, c)
			}
		}
		t.Children = kids[:min(len(kids), 12)]
		res.Folders = append(res.Folders, t)
	}
	sort.Slice(res.Folders, func(i, j int) bool { return res.Folders[i].Size > res.Folders[j].Size })
	if res.Folders == nil {
		res.Folders = []*folder{}
	}
	res.Seconds = time.Since(start).Seconds()
	return res, nil
}
