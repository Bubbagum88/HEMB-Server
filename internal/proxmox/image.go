package proxmox

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
	"github.com/Bubbagum88/hemb-server/internal/live"
)

// A VM's ready-made disk (Home Assistant OS) comes packed in an .ova on GitHub. HEMB passes the disk inside it
// straight on to the node while it downloads, so nothing is kept on HEMB's own small disk. Proxmox could download
// the .ova itself, but that needs rights the PVEAdmin role lacks, and a second storage to unpack it on.

// webClient downloads from the makers' site; no overall timeout (the caller's context has one).
var webClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: time.Minute}}

// release is one published version of a ready-made disk.
type release struct {
	Version string
	URL     string
	SHA256  string // hex
	Size    int64
}

// latestRelease asks GitHub for the newest release (never a beta: "latest" leaves those out) and the .ova in it.
func latestRelease(ctx context.Context, img *catalog.VMImage) (release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, img.Releases, nil)
	if err != nil {
		return release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := webClient.Do(req)
	if err != nil {
		return release{}, fmt.Errorf("looking up the newest %s: %w", img.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("looking up the newest %s: %s from %s", img.Name, resp.Status, img.Releases)
	}
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&rel); err != nil {
		return release{}, fmt.Errorf("looking up the newest %s: %w", img.Name, err)
	}
	want := strings.ReplaceAll(img.Asset, "{version}", rel.Tag)
	for _, a := range rel.Assets {
		if a.Name != want {
			continue
		}
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || len(sum) != 2*sha256.Size {
			return release{}, fmt.Errorf("%s has no SHA-256 to check the download with, so HEMB won't use it", want)
		}
		return release{Version: rel.Tag, URL: a.URL, SHA256: strings.ToLower(sum), Size: a.Size}, nil
	}
	return release{}, fmt.Errorf("%s %s has no file %s", img.Name, rel.Tag, want)
}

// progressReader says how far a download is, at most every few seconds.
type progressReader struct {
	r           io.Reader
	done, total int64
	said        time.Time
	say         func(string)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if time.Since(p.said) > 3*time.Second && p.total > 0 {
		p.said = time.Now()
		p.say(fmt.Sprintf("%d of %d MB", p.done>>20, p.total>>20))
	}
	return n, err
}

// uploadImage downloads the .ova and uploads the disk in it to the node's storage as name, checks the download's
// SHA-256, and returns the disk's volume ID. A download that doesn't match is taken off the storage again.
func (c *Client) uploadImage(ctx context.Context, img *catalog.VMImage, rel release, node, storage, name string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := webClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading %s %s: %w", img.Name, rel.Version, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s %s: %s", img.Name, rel.Version, resp.Status)
	}
	sum := sha256.New()
	body := io.TeeReader(&progressReader{r: resp.Body, total: rel.Size, said: time.Now(), say: func(s string) {
		live.Say(ctx, "downloading "+img.Name+" "+rel.Version+" to "+node+": "+s)
	}}, sum)
	tr := tar.NewReader(body)
	var size int64
	for size == 0 {
		h, err := tr.Next()
		if err == io.EOF {
			return "", fmt.Errorf("%s %s has no disk %s in it", img.Name, rel.Version, img.Disk)
		} else if err != nil {
			return "", fmt.Errorf("downloading %s %s: %w", img.Name, rel.Version, err)
		}
		if path.Clean(h.Name) == img.Disk && h.Typeflag == tar.TypeReg {
			size = h.Size
		}
	}
	vol := storage + ":import/" + name
	if err := c.uploadFile(ctx, node, storage, name, tr, size); err != nil {
		return "", fmt.Errorf("putting %s's disk on %s: %w", img.Name, node, err)
	}
	// the checksum covers the whole file: read what comes after the disk too
	if _, err := io.Copy(io.Discard, body); err != nil {
		return "", errors.Join(fmt.Errorf("downloading %s %s: %w", img.Name, rel.Version, err), c.deleteVolume(ctx, node, storage, vol))
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != rel.SHA256 {
		return "", errors.Join(fmt.Errorf("the download of %s %s is damaged (its SHA-256 doesn't match the published one): try again", img.Name, rel.Version), c.deleteVolume(ctx, node, storage, vol))
	}
	return vol, nil
}

// uploadFile sends a disk image to a storage's import folder and waits until Proxmox has checked it and put it there.
func (c *Client) uploadFile(ctx context.Context, node, storage, name string, r io.Reader, size int64) error {
	if c.Fingerprint == "" {
		return errors.New("no Proxmox certificate fingerprint: run hemb proxmox connect")
	}
	// Proxmox wants the length up front, so the form around the file is made first
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	if err := mw.WriteField("content", "import"); err != nil {
		return err
	}
	if _, err := mw.CreateFormFile("filename", name); err != nil {
		return err
	}
	head := form.Len()
	if err := mw.Close(); err != nil {
		return err
	}
	b := form.Bytes()
	p := "/nodes/" + url.PathEscape(node) + "/storage/" + url.PathEscape(storage) + "/upload"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api2/json"+p,
		io.MultiReader(bytes.NewReader(b[:head]), io.LimitReader(r, size), bytes.NewReader(b[head:])))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(b)) + size
	req.Header.Set("Authorization", "PVEAPIToken="+c.TokenID+"="+c.Secret)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	long := *c.client() // the same pinned certificate, without the short timeout for ordinary calls
	long.Timeout = 0
	resp, err := long.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var upid string
	if err := decode(resp, p, &upid); err != nil {
		return err
	}
	if upid == "" {
		return nil
	}
	return c.WaitTask(ctx, node, upid)
}

// deleteVolume removes a file from a storage.
func (c *Client) deleteVolume(ctx context.Context, node, storage, vol string) error {
	var upid string
	if err := c.do(ctx, http.MethodDelete, "/nodes/"+url.PathEscape(node)+"/storage/"+url.PathEscape(storage)+"/content/"+url.PathEscape(vol), nil, &upid); err != nil {
		return err
	}
	if upid == "" {
		return nil
	}
	return c.WaitTask(ctx, node, upid)
}

// hasVolume: the file is on the storage.
func (c *Client) hasVolume(ctx context.Context, node, storage, vol string) (bool, error) {
	var have []struct {
		VolID string `json:"volid"`
	}
	if err := c.Get(ctx, "/nodes/"+url.PathEscape(node)+"/storage/"+url.PathEscape(storage)+"/content?content=import", &have); err != nil {
		return false, err
	}
	for _, h := range have {
		if h.VolID == vol {
			return true, nil
		}
	}
	return false, nil
}

// allowImport turns on the content type Import for a storage when it is off; what it held before stays on.
func (c *Client) allowImport(ctx context.Context, storage string) (changed bool, err error) {
	var st struct {
		Content string `json:"content"`
	}
	if err := c.Get(ctx, "/storage/"+url.PathEscape(storage), &st); err != nil {
		return false, err
	}
	var kinds []string
	for _, k := range strings.Split(st.Content, ",") {
		if k = strings.TrimSpace(k); k == "import" {
			return false, nil
		} else if k != "" && k != "none" {
			kinds = append(kinds, k)
		}
	}
	kinds = append(kinds, "import")
	if err := c.do(ctx, http.MethodPut, "/storage/"+url.PathEscape(storage), url.Values{"content": {strings.Join(kinds, ",")}}, nil); err != nil {
		return false, fmt.Errorf("turning on Import for storage %s: %w. By hand: Datacenter > Storage > %s > Edit > Content, add Import", storage, err, storage)
	}
	return true, nil
}
