package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Bubbagum88/hemb-server/internal/events"
	"github.com/Bubbagum88/hemb-server/internal/web"
)

// hemb password: the user name and password for HEMB's own web page (internal/web/signin.go), set from the
// server's terminal: the first time, or when the password is forgotten. It signs every device out.
func cmdPassword(path string, args []string) error {
	fs := flag.NewFlagSet("password", flag.ContinueOnError)
	user := fs.String("user", "", "the user name (default: keep the current one, or admin)")
	off := fs.Bool("off", false, "turn the login off: only the access key link (hemb link) signs in")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if *off {
		if err := web.RemoveAccount(dir); err != nil {
			return err
		}
		events.Record(events.Me, events.Event{Kind: events.Access, Level: "done", Text: "turned the page's login off"})
		fmt.Println("The HEMB login is off, and every device is signed out. Sign in with the link hemb link prints.")
		return nil
	}
	name := *user
	if name == "" {
		if a, ok := web.ReadAccount(dir); ok {
			name = a.User
		} else {
			name = "admin"
		}
	}
	in := bufio.NewReader(os.Stdin)
	fmt.Printf("New password for the HEMB page (user %s), at least %d characters.\n", name, web.MinPassword)
	fmt.Println("(What you type is visible; HEMB keeps only a hash of it, in " + web.AccountPath(dir) + ")")
	pw := prompt(in, "Password: ")
	if pw == "" {
		return errors.New("nothing typed; nothing changed")
	}
	if again := prompt(in, "Again:    "); again != pw {
		return errors.New("the two didn't match; nothing changed")
	}
	if err := web.SetAccount(dir, name, pw); err != nil {
		return err
	}
	events.Record(events.Me, events.Event{Kind: events.Access, Level: "done", Text: "changed the page's login"})
	fmt.Printf("Saved. Open the HEMB page and sign in as %s; tick \"Remember this device\" to stay signed in.\n", name)
	fmt.Println("Every device that was signed in with the old password signs in again.")
	return nil
}
