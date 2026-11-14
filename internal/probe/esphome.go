package probe

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
)

// esphome says hello on the ESPHome native API (port 6053). A device with an encryption key answers
// with the encrypted-frame marker (0x01); one without answers with its name and firmware.
func esphome(ctx context.Context, t Target) Result {
	c, err := dial(ctx, t)
	if err != nil {
		return Result{Detail: friendly(err)}
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	// Plaintext frame: 0x00, varint length (0), varint type (1 = HelloRequest), empty message.
	if _, err := c.Write([]byte{0x00, 0x00, 0x01}); err != nil {
		return Result{Detail: friendly(err)}
	}
	r := bufio.NewReader(c)
	first, err := r.ReadByte()
	if err != nil {
		return Result{Detail: "connected, but it didn't answer like an ESPHome device"}
	}
	switch first {
	case 0x01:
		return Result{OK: true, Detail: "ESPHome device (encrypted API)"}
	case 0x00:
		size, err1 := readVarint(r)
		typ, err2 := readVarint(r)
		if err1 != nil || err2 != nil || typ != 2 || size > 4096 {
			return Result{OK: true, Detail: "ESPHome device"}
		}
		msg := make([]byte, size)
		if _, err := io.ReadFull(r, msg); err != nil {
			return Result{OK: true, Detail: "ESPHome device"}
		}
		f := protoStrings(msg) // HelloResponse: 3 server_info, 4 name
		d := "ESPHome device"
		if f[4] != "" {
			d += fmt.Sprintf(" %q", f[4])
		}
		if f[3] != "" {
			d += " (" + f[3] + ")"
		}
		return Result{OK: true, Detail: d}
	}
	return Result{Detail: "connected, but it didn't answer like an ESPHome device"}
}

func readVarint(r io.ByteReader) (uint64, error) {
	var v uint64
	for shift := 0; shift < 64; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		v |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return v, nil
		}
	}
	return 0, fmt.Errorf("varint too long")
}

// protoStrings pulls the length-delimited fields out of a protobuf message, by field number.
func protoStrings(b []byte) map[int]string {
	out := map[int]string{}
	r := strings.NewReader(string(b))
	for r.Len() > 0 {
		key, err := readVarint(r)
		if err != nil {
			return out
		}
		switch key & 7 {
		case 0:
			if _, err := readVarint(r); err != nil {
				return out
			}
		case 2:
			n, err := readVarint(r)
			if err != nil || n > uint64(r.Len()) {
				return out
			}
			buf := make([]byte, n)
			_, _ = io.ReadFull(r, buf)
			out[int(key>>3)] = string(buf)
		default:
			return out
		}
	}
	return out
}

var titleRE = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// Page reads a web page for identification: the status, the page title, and the text (first 256 KB,
// plus the Server header) to search.
func Page(ctx context.Context, host, port, path string) (status int, title, text string, err error) {
	u := fmt.Sprintf("http://%s/%s", net.JoinHostPort(host, port), strings.TrimPrefix(path, "/"))
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	text = resp.Header.Get("Server") + "\n" + string(b)
	if m := titleRE.FindStringSubmatch(text); m != nil {
		title = strings.TrimSpace(m[1])
	}
	return resp.StatusCode, title, text, nil
}
