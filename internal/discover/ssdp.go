package discover

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// The SSDP side: an M-SEARCH per search target to 239.255.255.250:1900. Devices answer the asker directly
// (unicast), with LOCATION naming their own UPnP description, which HEMB reads for the name and maker.

func msearch(st string) []byte {
	return []byte("M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\n" +
		"ST: " + st + "\r\n" +
		"USER-AGENT: HEMB/1 UPnP/1.1\r\n\r\n")
}

// ssdpAnswer is one device's reply to an M-SEARCH.
type ssdpAnswer struct {
	ST       string
	Location string
	USN      string
	Server   string
}

func parseSSDP(b []byte) (ssdpAnswer, bool) {
	rd := bufio.NewReader(bytes.NewReader(b))
	first, err := rd.ReadString('\n')
	if err != nil || !strings.HasPrefix(first, "HTTP/1.1 200") {
		return ssdpAnswer{}, false
	}
	var a ssdpAnswer
	for {
		line, err := rd.ReadString('\n')
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok {
			v = strings.TrimSpace(v)
			switch strings.ToUpper(strings.TrimSpace(k)) {
			case "ST":
				a.ST = v
			case "LOCATION":
				a.Location = v
			case "USN":
				a.USN = v
			case "SERVER":
				a.Server = v
			}
		}
		if err != nil {
			break
		}
	}
	return a, a.ST != ""
}

// description is the part of a UPnP device description HEMB reads.
type description struct {
	DeviceType   string
	FriendlyName string
	Manufacturer string
	ModelName    string
}

// describe reads the UPnP description at location, but only from the device that answered (from): HEMB asks
// the device itself and never follows a LOCATION to some other machine.
func describe(ctx context.Context, location string, from netip.Addr) (description, error) {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "http" {
		return description{}, fmt.Errorf("LOCATION %q isn't an http address", location)
	}
	if h, err := netip.ParseAddr(u.Hostname()); err != nil || h.Unmap() != from.Unmap() {
		return description{}, fmt.Errorf("LOCATION %q points away from the device that answered (%s)", location, from)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", location, nil)
	if err != nil {
		return description{}, err
	}
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return description{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return description{}, fmt.Errorf("description: HTTP %d", resp.StatusCode)
	}
	return parseDescription(io.LimitReader(resp.Body, 256<<10))
}

func parseDescription(r io.Reader) (description, error) {
	var doc struct {
		Device struct {
			DeviceType   string `xml:"deviceType"`
			FriendlyName string `xml:"friendlyName"`
			Manufacturer string `xml:"manufacturer"`
			ModelName    string `xml:"modelName"`
		} `xml:"device"`
	}
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return description{}, fmt.Errorf("description: %v", err)
	}
	d := doc.Device
	return description{
		DeviceType:   strings.TrimSpace(d.DeviceType),
		FriendlyName: strings.TrimSpace(d.FriendlyName),
		Manufacturer: strings.TrimSpace(d.Manufacturer),
		ModelName:    strings.TrimSpace(d.ModelName),
	}, nil
}
