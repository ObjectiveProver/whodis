# To do

whodis is a contract (`CONTRACT.md`) with a checker (`whodis check`), not a shared module. It doesn't provide or
set information by itself: the service owns its port, paths and settings, `whodis` exposes what already exists,
and ServiceMan and CaddyMan read it. Each project has its own code for its side of the contract, so that it
stays self-contained. ServiceMan, CaddyMan and Cinema have theirs, and nothing imports the Go module any more.

## In this order

- [ ] Install the current ServiceMan and CaddyMan on the server, and only then the current Cinema: the older
      tools reject an answer whose port is `"pending"`, as if the service had no `whodis`.
- [ ] **Bookshelf:** `whodis` instead of `serviceman-info` and `caddyman-info`.
- [ ] **Here:** remove `whodis.go`, `whodis_test.go`, `configfile/` and the README's "The Go module".
