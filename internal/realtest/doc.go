// Package realtest holds the tests that install real apps: they build hemb, run it the way a person does (apply,
// check, remove, add) against this machine's Docker, and look in each app's own API for what HEMB should have made
// there. They're skipped unless HEMB_TEST_APPS=1; the "real apps" workflow runs them every week. See
// docs/real-app-tests.md.
package realtest
