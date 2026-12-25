package metrics

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ProcUse is one host process at a moment: its share of the whole machine's CPU
// (100% = every core busy, like the host figure) and its resident memory.
type ProcUse struct {
	PID       int     `json:"pid"`
	Name      string  `json:"name"`
	Cmd       string  `json:"cmd,omitempty"`
	CPU       float64 `json:"cpu"`
	Mem       uint64  `json:"mem"`
	Container string  `json:"container,omitempty"` // Docker container the process runs in
}

type procPrev struct {
	ticks uint64
	start uint64 // start time tells a reused pid from the process it replaced
}

// ProcReader reads every process from the host /proc. CPU shares need two reads,
// so the first one reports zero CPU.
type ProcReader struct {
	proc      string
	page      uint64
	prevTotal uint64
	prev      map[int]procPrev
}

func NewProcReader(proc string) *ProcReader {
	return &ProcReader{proc: proc, page: uint64(os.Getpagesize()), prev: map[int]procPrev{}}
}

// Sample returns every process with nonzero CPU or memory, unsorted.
func (r *ProcReader) Sample() []ProcUse {
	total := r.totalTicks()
	dt := total - r.prevTotal
	primed := r.prevTotal > 0 && total > r.prevTotal
	r.prevTotal = total

	ents, err := os.ReadDir(r.proc)
	if err != nil {
		return nil
	}
	next := make(map[int]procPrev, len(r.prev))
	out := make([]ProcUse, 0, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		name, ticks, start, rss, ok := parseStat(r.read(pid, "stat"))
		if !ok {
			continue
		}
		next[pid] = procPrev{ticks, start}
		p := ProcUse{PID: pid, Name: name, Mem: rss * r.page}
		if primed {
			// A pid missing from the last read (or reused since) started after it,
			// so all its time falls in this interval: short-lived workers count too.
			var was uint64
			if pv, had := r.prev[pid]; had && pv.start == start && ticks >= pv.ticks {
				was = pv.ticks
			}
			p.CPU = min(float64(ticks-was)/float64(dt)*100, 100)
		}
		if p.CPU > 0 || p.Mem > 0 {
			out = append(out, p)
		}
	}
	r.prev = next
	return out
}

// Top returns the n processes ranked highest by key, with their command lines and
// containers filled in (read only for these, to keep a sample cheap).
func (r *ProcReader) Top(all []ProcUse, n int, key func(ProcUse) float64, ctrNames map[string]string) []ProcUse {
	s := make([]ProcUse, 0, len(all))
	for _, p := range all {
		if key(p) > 0 {
			s = append(s, p)
		}
	}
	sort.Slice(s, func(i, j int) bool { return key(s[i]) > key(s[j]) })
	if len(s) > n {
		s = s[:n]
	}
	out := make([]ProcUse, len(s))
	for i, p := range s {
		p.Cmd = cmdline(r.read(p.PID, "cmdline"))
		if id := containerID(r.read(p.PID, "cgroup")); id != "" {
			if nm, ok := ctrNames[id]; ok {
				p.Container = nm
			} else {
				p.Container = id[:12]
			}
		}
		out[i] = p
	}
	return out
}

func (r *ProcReader) read(pid int, name string) []byte {
	b, _ := os.ReadFile(filepath.Join(r.proc, strconv.Itoa(pid), name))
	return b
}

// totalTicks is the sum of every core's time from the first line of /proc/stat,
// the same denominator the host CPU figure uses.
func (r *ProcReader) totalTicks() uint64 {
	b, _ := os.ReadFile(filepath.Join(r.proc, "stat"))
	line, _, _ := bytes.Cut(b, []byte("\n"))
	f := strings.Fields(string(line))
	if len(f) < 2 || f[0] != "cpu" {
		return 0
	}
	var t uint64
	for i, v := range f[1:] {
		if i >= 8 { // guest time is already counted in user
			break
		}
		x, _ := strconv.ParseUint(v, 10, 64)
		t += x
	}
	return t
}

// parseStat reads /proc/[pid]/stat. The name sits in parentheses and may itself
// hold spaces or parentheses, so fields are counted from the last ')'.
func parseStat(b []byte) (name string, ticks, start, rss uint64, ok bool) {
	open, end := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
	if open < 0 || end < open {
		return
	}
	name = string(b[open+1 : end])
	f := strings.Fields(string(b[end+1:]))
	// f[0] is field 3 (state): utime is field 14, stime 15, starttime 22, rss 24.
	if len(f) < 22 {
		return
	}
	ut, _ := strconv.ParseUint(f[11], 10, 64)
	st, _ := strconv.ParseUint(f[12], 10, 64)
	start, _ = strconv.ParseUint(f[19], 10, 64)
	rssPages, _ := strconv.ParseInt(f[21], 10, 64)
	if rssPages > 0 {
		rss = uint64(rssPages)
	}
	return name, ut + st, start, rss, true
}

func cmdline(b []byte) string {
	s := strings.TrimSpace(strings.ReplaceAll(string(bytes.TrimRight(b, "\x00")), "\x00", " "))
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// containerID finds a container id in /proc/[pid]/cgroup. Paths differ by setup:
// systemd ".../docker-<id>.scope", cgroupfs "/docker/<id>", and, read from inside
// the gate's own cgroup namespace, a relative "/../<id>". So any path segment that
// is a 64-hex id, bare or as "<prefix>-<id>.scope", counts.
func containerID(b []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		_, path, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		_, path, _ = strings.Cut(path, ":") // "hierarchy:controllers:path"
		segs := strings.Split(path, "/")
		for i := len(segs) - 1; i >= 0; i-- {
			s := strings.TrimSuffix(segs[i], ".scope")
			if j := strings.LastIndexByte(s, '-'); j >= 0 {
				s = s[j+1:]
			}
			if len(s) == 64 && isHex(s) {
				return s
			}
		}
	}
	return ""
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
