// Package mqtt is a small MQTT 3.1.1 client: connect (with last will), publish (QoS 0, retained),
// subscribe (QoS 0) and keep-alive. It covers what Home Assistant's MQTT discovery needs and nothing
// more, so HEMB has no outside dependencies.
package mqtt

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Addr      string // host:port
	ClientID  string
	Username  string
	Password  string
	KeepAlive time.Duration
	WillTopic string // published by the broker if HEMB disappears
	WillMsg   string
}

type Handler func(topic string, payload []byte)

type Client struct {
	conn     net.Conn
	w        *bufio.Writer
	wmu      sync.Mutex
	handlers map[string]Handler
	hmu      sync.RWMutex
	nextID   uint16
	done     chan struct{}
	err      error
	once     sync.Once
}

var ErrRefused = errors.New("mqtt: connection refused")

func Dial(ctx context.Context, o Options) (*Client, error) {
	if o.KeepAlive == 0 {
		o.KeepAlive = 60 * time.Second
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", o.Addr)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn, w: bufio.NewWriter(conn), handlers: map[string]Handler{}, done: make(chan struct{})}
	if err := c.connect(o); err != nil {
		conn.Close()
		return nil, err
	}
	go c.readLoop()
	go c.pingLoop(o.KeepAlive)
	return c, nil
}

func (c *Client) connect(o Options) error {
	var vh []byte
	vh = appendString(vh, "MQTT")
	flags := byte(0x02) // clean session
	if o.WillTopic != "" {
		flags |= 0x04 | 0x20 // will, retained
	}
	if o.Username != "" {
		flags |= 0x80
		if o.Password != "" {
			flags |= 0x40
		}
	}
	vh = append(vh, 4, flags, byte(o.KeepAlive/time.Second>>8), byte(o.KeepAlive/time.Second))
	vh = appendString(vh, o.ClientID)
	if o.WillTopic != "" {
		vh = appendString(vh, o.WillTopic)
		vh = appendString(vh, o.WillMsg)
	}
	if o.Username != "" {
		vh = appendString(vh, o.Username)
		if o.Password != "" {
			vh = appendString(vh, o.Password)
		}
	}
	if err := c.send(0x10, vh); err != nil {
		return err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c.conn)
	typ, body, err := readPacket(r)
	if err != nil {
		return err
	}
	_ = c.conn.SetReadDeadline(time.Time{})
	if typ>>4 != 2 || len(body) < 2 {
		return fmt.Errorf("mqtt: expected CONNACK, got packet type %d", typ>>4)
	}
	if body[1] != 0 {
		reasons := map[byte]string{1: "bad protocol version", 2: "client id rejected", 3: "broker unavailable", 4: "bad username or password", 5: "not authorized"}
		return fmt.Errorf("%w: %s", ErrRefused, reasons[body[1]])
	}
	c.conn = &bufferedConn{Conn: c.conn, r: r} // keep anything already buffered
	return nil
}

// Publish sends a QoS 0 message.
func (c *Client) Publish(topic string, payload []byte, retain bool) error {
	var b []byte
	b = appendString(b, topic)
	b = append(b, payload...)
	h := byte(0x30)
	if retain {
		h |= 0x01
	}
	return c.send(h, b)
}

// Subscribe registers a handler for an exact topic (no wildcards) at QoS 0.
func (c *Client) Subscribe(topic string, h Handler) error {
	c.hmu.Lock()
	c.handlers[topic] = h
	c.nextID++
	id := c.nextID
	c.hmu.Unlock()
	b := []byte{byte(id >> 8), byte(id)}
	b = appendString(b, topic)
	b = append(b, 0)
	return c.send(0x82, b)
}

func (c *Client) Close() error {
	_ = c.send(0xE0, nil)
	c.stop(nil)
	return nil
}

// Done is closed when the connection ends; Err says why.
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Err() error            { <-c.done; return c.err }

func (c *Client) stop(err error) {
	c.once.Do(func() {
		c.err = err
		c.conn.Close()
		close(c.done)
	})
}

func (c *Client) send(header byte, body []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	c.w.WriteByte(header)
	c.w.Write(encodeLength(len(body)))
	c.w.Write(body)
	if err := c.w.Flush(); err != nil {
		c.stop(err)
		return err
	}
	return nil
}

func (c *Client) readLoop() {
	r := bufio.NewReader(c.conn)
	for {
		typ, body, err := readPacket(r)
		if err != nil {
			c.stop(err)
			return
		}
		if typ>>4 == 3 { // PUBLISH from the broker
			qos := (typ >> 1) & 3
			if len(body) < 2 {
				continue
			}
			n := int(body[0])<<8 | int(body[1])
			if len(body) < 2+n {
				continue
			}
			topic := string(body[2 : 2+n])
			payload := body[2+n:]
			if qos > 0 && len(payload) >= 2 {
				id := payload[:2]
				payload = payload[2:]
				_ = c.send(0x40, []byte{id[0], id[1]}) // PUBACK
			}
			c.hmu.RLock()
			h := c.handlers[topic]
			c.hmu.RUnlock()
			if h != nil {
				go h(topic, append([]byte(nil), payload...))
			}
		}
	}
}

func (c *Client) pingLoop(every time.Duration) {
	t := time.NewTicker(every / 2)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if err := c.send(0xC0, nil); err != nil {
				return
			}
		}
	}
}

func readPacket(r *bufio.Reader) (byte, []byte, error) {
	typ, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, mult := 0, 1
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		n += int(b&0x7f) * mult
		if b&0x80 == 0 {
			break
		}
		mult *= 128
	}
	if n > 4<<20 {
		return 0, nil, fmt.Errorf("mqtt: packet too large (%d bytes)", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return typ, body, nil
}

func encodeLength(n int) []byte {
	var out []byte
	for {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

func appendString(b []byte, s string) []byte {
	return append(append(b, byte(len(s)>>8), byte(len(s))), s...)
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// AddrFromURL turns tcp://host:port (port optional) into host:port.
func AddrFromURL(u string) string {
	a := strings.TrimPrefix(u, "tcp://")
	if !strings.Contains(a, ":") {
		a += ":1883"
	}
	return a
}
