package mqtt

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"
)

// fakeBroker accepts one client, checks CONNECT, records PUBLISH topics, and can send a PUBLISH back.
func fakeBroker(t *testing.T, want func(user, pass string) byte) (addr string, pubs chan string, send chan [2]string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pubs, send = make(chan string, 64), make(chan [2]string, 4)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		typ, body, err := readPacket(r)
		if err != nil || typ != 0x10 {
			t.Errorf("want CONNECT, got %x %v", typ, err)
			return
		}
		user, pass := parseConnect(body)
		code := want(user, pass)
		conn.Write([]byte{0x20, 2, 0, code})
		if code != 0 {
			return
		}
		go func() {
			for m := range send {
				var b []byte
				b = appendString(b, m[0])
				b = append(b, m[1]...)
				conn.Write(append(append([]byte{0x30}, encodeLength(len(b))...), b...))
			}
		}()
		for {
			typ, body, err := readPacket(r)
			if err != nil {
				return
			}
			switch typ >> 4 {
			case 3:
				n := int(body[0])<<8 | int(body[1])
				pubs <- string(body[2 : 2+n])
			case 8: // SUBSCRIBE -> SUBACK
				conn.Write([]byte{0x90, 3, body[0], body[1], 0})
			case 12: // PINGREQ
				conn.Write([]byte{0xD0, 0})
			}
		}
	}()
	return ln.Addr().String(), pubs, send
}

func parseConnect(b []byte) (user, pass string) {
	str := func(i int) (string, int) { n := int(b[i])<<8 | int(b[i+1]); return string(b[i+2 : i+2+n]), i + 2 + n }
	_, i := str(0) // "MQTT"
	flags := b[i+1]
	i += 4
	_, i = str(i) // client id
	if flags&0x04 != 0 {
		_, i = str(i)
		_, i = str(i)
	}
	if flags&0x80 != 0 {
		user, i = str(i)
	}
	if flags&0x40 != 0 {
		pass, _ = str(i)
	}
	return
}

func TestPublishSubscribe(t *testing.T) {
	addr, pubs, send := fakeBroker(t, func(u, p string) byte {
		if u == "hemb" && p == "secret" {
			return 0
		}
		return 4
	})
	c, err := Dial(context.Background(), Options{Addr: addr, ClientID: "t", Username: "hemb", Password: "secret",
		WillTopic: "hemb/x/availability", WillMsg: "offline", KeepAlive: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got := make(chan string, 1)
	if err := c.Subscribe("hemb/x/cmd/backup_now", func(_ string, p []byte) { got <- string(p) }); err != nil {
		t.Fatal(err)
	}
	if err := c.Publish("hemb/x/state", []byte(`{"status":"ok"}`), true); err != nil {
		t.Fatal(err)
	}
	select {
	case topic := <-pubs:
		if topic != "hemb/x/state" {
			t.Fatalf("broker got topic %q", topic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publish never reached the broker")
	}
	send <- [2]string{"hemb/x/cmd/backup_now", "PRESS"}
	select {
	case p := <-got:
		if p != "PRESS" {
			t.Fatalf("handler got %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscribed message never arrived")
	}
}

func TestBadPassword(t *testing.T) {
	addr, _, _ := fakeBroker(t, func(u, p string) byte { return 4 })
	_, err := Dial(context.Background(), Options{Addr: addr, ClientID: "t", Username: "hemb", Password: "wrong"})
	if err == nil {
		t.Fatal("expected refusal")
	}
}

func TestLengthEncoding(t *testing.T) {
	for _, n := range []int{0, 127, 128, 16383, 16384, 2097151} {
		enc := encodeLength(n)
		r := bufio.NewReader(&byteReader{b: append(append([]byte{0x30}, enc...), make([]byte, n)...)})
		_, body, err := readPacket(r)
		if err != nil || len(body) != n {
			t.Fatalf("n=%d: got %d %v", n, len(body), err)
		}
	}
}

type byteReader struct{ b []byte }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, net.ErrClosed
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}
