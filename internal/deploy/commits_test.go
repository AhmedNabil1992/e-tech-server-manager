package deploy

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func packObject(typ int, data []byte, base string) []byte {
	var b bytes.Buffer
	size := len(data)
	c := byte(typ<<4) | byte(size&15)
	size >>= 4
	for size > 0 {
		b.WriteByte(c | 0x80)
		c = byte(size & 0x7f)
		size >>= 7
	}
	b.WriteByte(c)
	if base != "" {
		raw, _ := hex.DecodeString(base)
		b.Write(raw)
	}
	zw := zlib.NewWriter(&b)
	zw.Write(data)
	zw.Close()
	return b.Bytes()
}

func commitBody(parent, msg string, when int) string {
	s := "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n"
	if parent != "" {
		s += "parent " + parent + "\n"
	}
	return s + fmt.Sprintf("author Ada Lovelace <ada@example.com> %d +0200\ncommitter Ada <ada@example.com> %d +0200\n\n%s\n\nMore text.\n", when, when, msg)
}

func sha(body string) string {
	h := sha1.Sum([]byte(fmt.Sprintf("commit %d\x00%s", len(body), body)))
	return hex.EncodeToString(h[:])
}

func TestReadFetch(t *testing.T) {
	c1 := commitBody("", "First", 1700000000)
	id1 := sha(c1)
	c2 := commitBody(id1, "Second", 1700000100)
	id2 := sha(c2)
	c3 := commitBody(id2, "Third: as a delta of the second", 1700000200)
	id3 := sha(c3)

	// c3 as a delta of c2: copy c2's tree line, insert the rest.
	treeLine := len("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n")
	rest := c3[treeLine:]
	var delta []byte
	delta = binary.AppendUvarint(delta, uint64(len(c2)))
	delta = binary.AppendUvarint(delta, uint64(len(c3)))
	delta = append(delta, 0x80|0x10, byte(treeLine)) // copy offset 0, size treeLine
	for len(rest) > 0 {
		n := min(len(rest), 127)
		delta = append(delta, byte(n))
		delta = append(delta, rest[:n]...)
		rest = rest[n:]
	}

	var pack bytes.Buffer
	pack.WriteString("PACK")
	binary.Write(&pack, binary.BigEndian, uint32(2))
	binary.Write(&pack, binary.BigEndian, uint32(4))
	pack.Write(packObject(objCommit, []byte(c2), ""))
	pack.Write(packObject(objRefDelta, delta, id2))
	pack.Write(packObject(objCommit, []byte(c1), ""))
	pack.Write(packObject(objBlob, []byte("never read"), ""))

	var resp strings.Builder
	resp.WriteString(pkt("shallow " + id1 + "\n"))
	resp.WriteString("0000")
	resp.WriteString(pkt("NAK\n"))
	resp.WriteString(pkt("\x02Counting objects\n"))
	p := pack.Bytes()
	for len(p) > 0 { // small side-band packets, to split objects across them
		n := min(len(p), 50)
		resp.WriteString(pkt("\x01" + string(p[:n])))
		p = p[n:]
	}
	resp.WriteString("0000")

	got, err := readFetch(bufio.NewReader(strings.NewReader(resp.String())), id3, "shallow side-band-64k filter", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != id3 || got[1].ID != id2 || got[2].ID != id1 {
		t.Fatalf("commits: %+v", got)
	}
	if got[0].Subject != "Third: as a delta of the second" || got[0].Author != "Ada Lovelace" || got[0].When.Unix() != 1700000200 {
		t.Errorf("first commit: %+v", got[0])
	}

	// Only as many as asked for.
	got, err = readFetch(bufio.NewReader(strings.NewReader(resp.String())), id3, "shallow side-band-64k", 2)
	if err != nil || len(got) != 2 {
		t.Fatalf("limit 2: %v %+v", err, got)
	}

	// Empty side-band packet (0004) must be ignored instead of panicking.
	withEmpty := strings.Replace(resp.String(), pkt("\x02Counting objects\n"), pkt("\x02Counting objects\n")+"0004", 1)
	got, err = readFetch(bufio.NewReader(strings.NewReader(withEmpty)), id3, "shallow side-band-64k", 5)
	if err != nil || len(got) != 3 {
		t.Fatalf("empty side-band pkt: %v %+v", err, got)
	}
}

func TestFetchRequest(t *testing.T) {
	if _, err := fetchRequest("abc", "side-band-64k", 5); err == nil {
		t.Error("a server without shallow fetch was accepted")
	}
	b, err := fetchRequest("abc", "multi_ack shallow side-band-64k filter no-progress", 5)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"want abc shallow side-band-64k no-progress filter", "deepen 5\n", "filter tree:0\n", "0000", "done\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("request lacks %q: %q", want, s)
		}
	}
	if strings.Contains(s, "ofs-delta") || strings.Contains(s, "thin-pack") {
		t.Errorf("request asks for deltas it cannot read: %q", s)
	}
}
