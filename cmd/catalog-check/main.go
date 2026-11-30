// catalog-check asks every registry whether each image in the catalog still exists, and every component's
// homepage whether it still answers. The weekly catalog refresh workflow runs it and opens an issue when
// something moved, so a renamed image is found before an install fails on it.
//
//	go run ./cmd/catalog-check            prints a Markdown report; exit status 1 when something moved
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bubbagum88/hemb-server/catalog"
)

type finding struct{ component, what, problem string }

func main() {
	cat, err := catalog.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 30 * time.Second}

	// one check per image or URL, however many components use it
	targets := map[string][]string{} // "image <ref>" or "homepage <url>" -> component ids
	for _, c := range cat.List {
		if c.Homepage != "" && !strings.HasPrefix(c.Homepage, ownRepo) {
			targets["homepage "+c.Homepage] = append(targets["homepage "+c.Homepage], c.ID)
		}
		for _, f := range Files(c) {
			b, err := c.File(f)
			if err != nil {
				continue
			}
			cf, err := catalog.ParseCompose(string(b))
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s/%s: %v\n", c.ID, f, err)
				continue
			}
			for _, img := range cf.Images() {
				k := "image " + Defaults(img)
				if ids := targets[k]; len(ids) == 0 || ids[len(ids)-1] != c.ID {
					targets[k] = append(targets[k], c.ID)
				}
			}
		}
	}

	var (
		mu             sync.Mutex
		moved, unknown []finding
		wg             sync.WaitGroup
		sem            = make(chan struct{}, 4)
		counts         = map[string]int{}
	)
	for k, ids := range targets {
		wg.Add(1)
		go func(k string, ids []string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			kind, target, _ := strings.Cut(k, " ")
			var err error
			if kind == "image" {
				err = CheckImage(ctx, client, target)
			} else {
				err = checkURL(ctx, client, target)
			}
			mu.Lock()
			defer mu.Unlock()
			counts[kind]++
			if err == nil {
				return
			}
			f := finding{strings.Join(ids, ", "), kind + " `" + target + "`", err.Error()}
			if _, ok := err.(Moved); ok {
				moved = append(moved, f)
			} else {
				unknown = append(unknown, f)
			}
		}(k, ids)
	}
	wg.Wait()

	fmt.Printf("Checked %d images and %d homepages in %d components.\n\n", counts["image"], counts["homepage"], len(cat.List))
	table := func(title string, fs []finding) {
		sort.Slice(fs, func(a, b int) bool { return fs[a].component+fs[a].what < fs[b].component+fs[b].what })
		fmt.Printf("### %s\n\n| Component | What | Problem |\n|---|---|---|\n", title)
		for _, f := range fs {
			fmt.Printf("| %s | %s | %s |\n", f.component, f.what, strings.ReplaceAll(f.problem, "|", "/"))
		}
		fmt.Println()
	}
	if len(moved) > 0 {
		table("Moved or gone", moved)
		fmt.Print("Fix the component's manifest or compose file (catalog/components/<id>/), verifying the new name on the project's own site.\n\n")
	}
	if len(unknown) > 0 {
		table("Couldn't check (rate limits, timeouts, sites that refuse robots): tried again next week", unknown)
	}
	if len(moved) == 0 {
		fmt.Println("Nothing has moved.")
		return
	}
	os.Exit(1)
}

// ownRepo: HEMB's own pages; the repository is private for now, so they answer 404 to anyone signed out.
const ownRepo = "https://github.com/Bubbagum88/"

// Moved is a definite answer that something is gone (as opposed to a network error or a rate limit).
type Moved struct{ msg string }

func (m Moved) Error() string { return m.msg }

// Files are the compose files a component installs, overlays included.
func Files(c catalog.Component) []string {
	set := map[string]bool{}
	for _, s := range c.Install {
		if strings.HasSuffix(s.File, ".yaml") {
			set[s.File] = true
		}
	}
	for _, o := range c.Options {
		for _, f := range o.Overlay {
			set[f] = true
		}
	}
	var out []string
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

var shellDefault = regexp.MustCompile(`\$\{[A-Za-z_]+:-([^}]*)\}`)

// Defaults replaces ${VAR:-default} with its default (Immich's ${IMMICH_VERSION:-release}).
func Defaults(s string) string { return shellDefault.ReplaceAllString(s, "$1") }

// Ref splits an image reference into its registry API host, repository and tag, the way Docker reads it.
func Ref(image string) (host, repo, tag string) {
	name, tag := image, "latest"
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		name, tag = image[:i], image[i+1:]
	}
	if i := strings.Index(name, "@"); i >= 0 {
		name, tag = name[:i], name[i+1:]
	}
	first, rest, ok := strings.Cut(name, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, repo = first, rest
	} else {
		host, repo = "registry-1.docker.io", name
		if !strings.Contains(name, "/") {
			repo = "library/" + name
		}
	}
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	return host, repo, tag
}

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// CheckImage asks the image's registry for its manifest, getting an anonymous pull token first when the
// registry asks for one (Docker Hub, GitHub, lscr.io and Quay all do).
func CheckImage(ctx context.Context, client *http.Client, image string) error {
	host, repo, tag := Ref(image)
	url := "https://" + host + "/v2/" + repo + "/manifests/" + tag
	head := func(token string) (*http.Response, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		req.Header.Set("Accept", manifestTypes)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return client.Do(req)
	}
	resp, err := head("")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests { // Docker Hub: wait as long as it asks (up to a minute), once
		wait := 30 * time.Second
		if s, err := time.ParseDuration(resp.Header.Get("Retry-After") + "s"); err == nil && s < time.Minute {
			wait = s
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		if resp, err = head(""); err != nil {
			return err
		}
		resp.Body.Close()
	}
	if resp.StatusCode == http.StatusUnauthorized {
		token, err := anonToken(ctx, client, resp.Header.Get("WWW-Authenticate"))
		if err != nil {
			return err
		}
		if resp, err = head(token); err != nil {
			return err
		}
		resp.Body.Close()
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return Moved{fmt.Sprintf("not found: the image or its tag %q is gone or renamed", tag)}
	case resp.StatusCode == http.StatusUnauthorized:
		return Moved{"refused with a pull token: the image is private, renamed or removed"}
	default:
		return fmt.Errorf("registry answered %s", resp.Status)
	}
}

var authParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

func anonToken(ctx context.Context, client *http.Client, challenge string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", fmt.Errorf("registry wants %q, not an anonymous token", challenge)
	}
	p := map[string]string{}
	for _, m := range authParam.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p["realm"], nil)
	q := req.URL.Query()
	for _, k := range []string{"service", "scope"} {
		if p[k] != "" {
			q.Set(k, p[k])
		}
	}
	req.URL.RawQuery = q.Encode()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", Moved{"no anonymous pull token (" + resp.Status + "): the image is private, renamed or removed"}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token request: %s", resp.Status)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var raw struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return "", err
	}
	if raw.Token != "" {
		return raw.Token, nil
	}
	return raw.AccessToken, nil
}

// checkURL: the homepage answers with something other than "not found" or "gone". Some sites refuse robots
// (403, 429), which says nothing about the page, so only 404 and 410 count as moved.
func checkURL(ctx context.Context, client *http.Client, url string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("User-Agent", "hemb-catalog-check")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("unreachable: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return Moved{"answers " + resp.Status}
	}
	return nil
}
