package deploy

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Commit is one commit of a branch, as the panel lists it.
type Commit struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	When    time.Time `json:"when,omitzero"`
}

// Commits reads the newest n commits of branch, following first parents from its tip,
// without a git binary: a fetch n commits deep that asks for no files (where the
// server allows it) and stops reading once the commits are in. For an SSH remote it
// also returns a host key line learned on first contact.
func Commits(ctx context.Context, repo, branch string, a Access, n int) ([]Commit, string, error) {
	r, err := ParseRemote(repo)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if r.SSH {
		return commitsSSH(ctx, r, a, branch, n)
	}
	list, err := commitsHTTP(ctx, r, a, branch, n)
	return list, "", err
}

func commitsSSH(ctx context.Context, r Remote, a Access, branch string, n int) ([]Commit, string, error) {
	c, learned, err := dialUploadPack(ctx, r, a)
	if err != nil {
		return nil, learned, err
	}
	defer c.Close()
	refs, caps, err := parseAdvert(c.out, nil)
	if err != nil {
		return nil, learned, c.explain(err)
	}
	head, ok := refs["refs/heads/"+branch]
	if !ok {
		_, _ = c.stdin.Write([]byte("0000"))
		return nil, learned, fmt.Errorf("the repository has no branch %q", branch)
	}
	req, err := fetchRequest(head, caps, n)
	if err != nil {
		return nil, learned, err
	}
	if _, err := c.stdin.Write(req); err != nil {
		return nil, learned, c.explain(err)
	}
	list, err := readFetch(c.out, head, caps, n)
	if err != nil {
		return nil, learned, c.explain(err)
	}
	return list, learned, nil
}

func commitsHTTP(ctx context.Context, r Remote, a Access, branch string, n int) ([]Commit, error) {
	refs, caps, err := advertiseHTTP(ctx, r, a)
	if err != nil {
		return nil, err
	}
	head, ok := refs["refs/heads/"+branch]
	if !ok {
		return nil, fmt.Errorf("the repository has no branch %q", branch)
	}
	body, err := fetchRequest(head, caps, n)
	if err != nil {
		return nil, err
	}
	c, req, err := gitRequest(ctx, r, a, http.MethodPost, "/git-upload-pack", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Accept", "application/x-git-upload-pack-result")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach %s: %v", r.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusErr(r, a, resp.StatusCode)
	}
	return readFetch(bufio.NewReaderSize(io.LimitReader(resp.Body, 64<<20), 64<<10), head, caps, n)
}

func hasCap(caps, name string) bool {
	for _, c := range strings.Fields(caps) {
		if c == name {
			return true
		}
	}
	return false
}

func pktLine(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// fetchRequest asks for the commit want, n commits deep, without trees and files when
// the server can filter them. Without ofs-delta and thin-pack, every delta in the
// pack names a base that is in the pack too.
func fetchRequest(want, caps string, n int) ([]byte, error) {
	if !hasCap(caps, "shallow") {
		return nil, errors.New("the git server cannot send only the newest commits (no shallow fetch)")
	}
	ask := []string{"shallow"}
	switch {
	case hasCap(caps, "side-band-64k"):
		ask = append(ask, "side-band-64k")
	case hasCap(caps, "side-band"):
		ask = append(ask, "side-band")
	}
	for _, c := range []string{"no-progress", "filter"} {
		if hasCap(caps, c) {
			ask = append(ask, c)
		}
	}
	ask = append(ask, "agent=git/2.45.0")
	var b strings.Builder
	b.WriteString(pktLine("want " + want + " " + strings.Join(ask, " ") + "\n"))
	b.WriteString(pktLine("deepen " + strconv.Itoa(n) + "\n"))
	if hasCap(caps, "filter") {
		b.WriteString(pktLine("filter tree:0\n"))
	}
	b.WriteString("0000")
	b.WriteString(pktLine("done\n"))
	return []byte(b.String()), nil
}

// readFetch reads the server's answer to fetchRequest: the shallow list, NAK, then
// the pack, which may come in side-band packets.
func readFetch(br *bufio.Reader, head, caps string, n int) ([]Commit, error) {
	for { // the shallow list ends with a flush
		line, err := readPkt(br)
		if err != nil {
			return nil, err
		}
		if line == nil {
			break
		}
		if s := string(line); strings.HasPrefix(s, "ERR ") {
			return nil, fmt.Errorf("git server: %s", strings.TrimSpace(s[4:]))
		}
	}
	line, err := readPkt(br)
	if err != nil {
		return nil, err
	}
	if s := strings.TrimSpace(string(line)); s != "NAK" && !strings.HasPrefix(s, "ACK") {
		if strings.HasPrefix(s, "ERR ") {
			return nil, fmt.Errorf("git server: %s", s[4:])
		}
		return nil, fmt.Errorf("unexpected answer from the git server: %q", firstLine(s))
	}
	var pack packReader = br
	if hasCap(caps, "side-band-64k") || hasCap(caps, "side-band") {
		pack = bufio.NewReaderSize(&sideband{r: br}, 64<<10)
	}
	objs, err := packCommits(pack, hasCap(caps, "object-format=sha256"))
	if err != nil {
		return nil, err
	}
	var out []Commit
	for id := head; id != "" && len(out) < n; {
		c, ok := objs[id]
		if !ok {
			break
		}
		out = append(out, c.Commit)
		id = c.parent
	}
	if len(out) == 0 {
		return nil, errors.New("the git server sent no commits")
	}
	return out, nil
}

// sideband reads the pack out of side-band packets: band 1 is the pack, band 2
// progress, band 3 an error.
type sideband struct {
	r   *bufio.Reader
	buf []byte
	eof bool
}

func (s *sideband) Read(p []byte) (int, error) {
	for len(s.buf) == 0 {
		if s.eof {
			return 0, io.EOF
		}
		line, err := readPkt(s.r)
		if err != nil {
			return 0, err
		}
		if line == nil {
			s.eof = true
			continue
		}
		if len(line) == 0 {
			continue
		}
		switch line[0] {
		case 1:
			s.buf = line[1:]
		case 3:
			return 0, fmt.Errorf("git server: %s", strings.TrimSpace(string(line[1:])))
		}
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n, nil
}

type packCommit struct {
	Commit
	parent string
}

type packReader interface {
	io.Reader
	io.ByteReader
}

const (
	objCommit   = 1
	objTree     = 2
	objBlob     = 3
	objTag      = 4
	objOfsDelta = 6
	objRefDelta = 7
	maxCommit   = 1 << 20 // a commit object larger than this is not read
)

// packCommits reads the commits of a pack. Git writes commits first, so it stops at
// the first tree or file: a server that cannot filter is not read to the end.
func packCommits(r packReader, sha256Repo bool) (map[string]packCommit, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, fmt.Errorf("reading the pack: %w", err)
	}
	if string(hdr[:4]) != "PACK" {
		return nil, errors.New("the git server did not send a pack")
	}
	count := binary.BigEndian.Uint32(hdr[8:])
	hashLen, newHash := 20, sha1.New
	if sha256Repo {
		hashLen, newHash = 32, sha256.New
	}
	raw := map[string][]byte{} // commit bodies by id, as bases for deltas
	out := map[string]packCommit{}
	for i := uint32(0); i < count; i++ {
		c, err := r.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("reading the pack: %w", err)
		}
		typ, size := int(c>>4&7), uint64(c&15)
		for shift := 4; c&0x80 != 0; shift += 7 {
			if c, err = r.ReadByte(); err != nil {
				return nil, fmt.Errorf("reading the pack: %w", err)
			}
			if shift > 56 {
				return nil, errors.New("bad object size in the pack")
			}
			size |= uint64(c&0x7f) << shift
		}
		var base string
		switch typ {
		case objTree, objBlob:
			return out, nil // the commits are all in
		case objRefDelta:
			b := make([]byte, hashLen)
			if _, err := io.ReadFull(r, b); err != nil {
				return nil, fmt.Errorf("reading the pack: %w", err)
			}
			base = hex.EncodeToString(b)
		case objOfsDelta: // not asked for: read past its offset
			for {
				if c, err = r.ReadByte(); err != nil {
					return nil, fmt.Errorf("reading the pack: %w", err)
				}
				if c&0x80 == 0 {
					break
				}
			}
		case objCommit, objTag:
		default:
			return nil, fmt.Errorf("unknown object type %d in the pack", typ)
		}
		if size > maxCommit {
			return out, nil
		}
		data, err := inflate(r, size)
		if err != nil {
			return nil, err
		}
		if typ == objRefDelta {
			src, ok := raw[base]
			if !ok {
				continue // a delta of something other than a commit
			}
			if data, err = applyDelta(src, data); err != nil {
				return nil, err
			}
			typ = objCommit
		}
		if typ != objCommit {
			continue
		}
		id := objectID(newHash(), "commit", data)
		raw[id] = data
		out[id] = parseCommit(id, data)
	}
	return out, nil
}

func objectID(h hash.Hash, typ string, data []byte) string {
	fmt.Fprintf(h, "%s %d\x00", typ, len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// inflate reads one zlib stream of size bytes. Reading from an io.ByteReader, zlib
// takes no byte past the stream, so the next object starts where it ends.
func inflate(r packReader, size uint64) ([]byte, error) {
	zr, err := zlib.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("reading the pack: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(zr, int64(size)+1))
	if err != nil {
		return nil, fmt.Errorf("reading the pack: %w", err)
	}
	if uint64(len(data)) != size {
		return nil, errors.New("an object in the pack has the wrong size")
	}
	if _, err := io.Copy(io.Discard, zr); err != nil { // its checksum
		return nil, fmt.Errorf("reading the pack: %w", err)
	}
	return data, nil
}

// applyDelta rebuilds an object from its base and a git delta.
func applyDelta(base, delta []byte) ([]byte, error) {
	bad := errors.New("a delta in the pack is not valid")
	varint := func() (uint64, bool) {
		var v uint64
		for shift := 0; len(delta) > 0 && shift < 64; shift += 7 {
			c := delta[0]
			delta = delta[1:]
			v |= uint64(c&0x7f) << shift
			if c&0x80 == 0 {
				return v, true
			}
		}
		return 0, false
	}
	srcSize, ok1 := varint()
	dstSize, ok2 := varint()
	if !ok1 || !ok2 || srcSize != uint64(len(base)) || dstSize > maxCommit {
		return nil, bad
	}
	out := make([]byte, 0, dstSize)
	for len(delta) > 0 {
		op := delta[0]
		delta = delta[1:]
		if op&0x80 != 0 {
			var off, n uint64
			for i := 0; i < 7; i++ {
				if op&(1<<i) == 0 {
					continue
				}
				if len(delta) == 0 {
					return nil, bad
				}
				if i < 4 {
					off |= uint64(delta[0]) << (8 * i)
				} else {
					n |= uint64(delta[0]) << (8 * (i - 4))
				}
				delta = delta[1:]
			}
			if n == 0 {
				n = 0x10000
			}
			if off+n > uint64(len(base)) {
				return nil, bad
			}
			out = append(out, base[off:off+n]...)
		} else if op != 0 {
			if int(op) > len(delta) {
				return nil, bad
			}
			out = append(out, delta[:op]...)
			delta = delta[op:]
		} else {
			return nil, bad
		}
	}
	if uint64(len(out)) != dstSize {
		return nil, bad
	}
	return out, nil
}

// parseCommit reads a commit object: its first parent, author and subject.
func parseCommit(id string, data []byte) packCommit {
	c := packCommit{Commit: Commit{ID: id}}
	head, msg, _ := strings.Cut(string(data), "\n\n")
	for _, l := range strings.Split(head, "\n") {
		k, v, _ := strings.Cut(l, " ")
		switch k {
		case "parent":
			if c.parent == "" {
				c.parent = v
			}
		case "author":
			c.Author, c.When = parseSignature(v)
		}
	}
	c.Subject = strings.TrimSpace(firstLine(strings.TrimSpace(msg)))
	if len(c.Subject) > 200 {
		c.Subject = c.Subject[:200] + "…"
	}
	return c
}

// parseSignature reads "Name <email> 1700000000 +0200".
func parseSignature(s string) (string, time.Time) {
	i := strings.LastIndex(s, ">")
	j := strings.LastIndex(s, "<")
	if i < 0 || j < 0 || j > i {
		return strings.TrimSpace(s), time.Time{}
	}
	name := strings.TrimSpace(s[:j])
	f := strings.Fields(s[i+1:])
	if len(f) == 0 {
		return name, time.Time{}
	}
	sec, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return name, time.Time{}
	}
	return name, time.Unix(sec, 0).UTC()
}

// commitsSeen is the last read of an app's newest commits.
type commitsSeen struct {
	repo, branch, head string // what was read
	list               []Commit
	err                error
	at                 time.Time
}

const (
	// CommitsShown is how many of a branch's newest commits the panel lists.
	CommitsShown = 5
	commitsFresh = 2 * time.Minute  // a read is used again this long
	commitsRetry = 30 * time.Second // a failed one, this long
)

// AppCommits returns the newest commits of an app's branch. A read is kept a while,
// and read again sooner when a push or the poller saw the branch move.
func (m *Manager) AppCommits(ctx context.Context, appID string) ([]Commit, error) {
	snap := m.st.Snapshot()
	a := snap.App(appID)
	if a == nil {
		return nil, errors.New("app not found")
	}
	m.cmu.Lock()
	e, ok := m.commits[appID]
	m.cmu.Unlock()
	if ok && e.repo == a.Repo && e.branch == a.Branch && (a.Head == "" || e.err != nil || e.head == a.Head) {
		ttl := commitsFresh
		if e.err != nil {
			ttl = commitsRetry
		}
		if time.Since(e.at) < ttl {
			return e.list, e.err
		}
	}
	list, learned, err := Commits(ctx, a.Repo, a.Branch, access(a), CommitsShown)
	m.learn(appID, learned)
	e = commitsSeen{repo: a.Repo, branch: a.Branch, list: list, err: err, at: time.Now()}
	if len(list) > 0 {
		e.head = list[0].ID
	}
	m.cmu.Lock()
	m.commits[appID] = e
	m.cmu.Unlock()
	return list, err
}

// HeadCommit returns the last read commit at the tip of an app's branch without
// waiting on the repository: when there is no fresh read, one starts in the
// background and a later call has it. ok is false while nothing is known yet.
func (m *Manager) HeadCommit(appID string) (c Commit, ok bool) {
	snap := m.st.Snapshot()
	a := snap.App(appID)
	if a == nil {
		return Commit{}, false
	}
	m.cmu.Lock()
	e, seen := m.commits[appID]
	match := seen && e.repo == a.Repo && e.branch == a.Branch
	fresh := match && (a.Head == "" || e.err != nil || e.head == a.Head)
	if fresh {
		ttl := commitsFresh
		if e.err != nil {
			ttl = commitsRetry
		}
		fresh = time.Since(e.at) < ttl
	}
	start := !fresh && !m.reading[appID]
	if start {
		m.reading[appID] = true
	}
	m.cmu.Unlock()
	if start {
		go func() {
			_, _ = m.AppCommits(m.bg, appID)
			m.cmu.Lock()
			delete(m.reading, appID)
			m.cmu.Unlock()
		}()
	}
	if match && len(e.list) > 0 && (a.Head == "" || e.list[0].ID == a.Head) {
		return e.list[0], true
	}
	return Commit{}, false
}
