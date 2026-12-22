# To do

**The rule (Jaime, 2026-12-21):** whodis doesn't provide or set information by itself. The service owns its
information (port, paths, settings). whodis takes what already exists and exposes it, and ServiceMan and
CaddyMan read it.

**Decided (2026-12-22):** whodis is a contract (`CONTRACT.md`) with a checker (`whodis check`), not a shared
module. Each project has its own code for it. What's left is moving the projects off the Go module.

## In this order

The tools go first: with the module's code they reject any answer whose port is `"pending"`, as if the service
had no `whodis`.

- [ ] **ServiceMan and CaddyMan:** their own code for asking a service (now `Query`, `Cache`, `Info` and its
      methods), following "Rules for consumers". New compared with the module: `"pending"` for `port`,
      `data_dir` and `env_file`, and using only the major versions they know.
- [ ] Install both on the server before any service that answers `"pending"`.
- [ ] **Cinema:** its own code for the answer and for what else it takes from the module: `ClaimPort`,
      `ReadPort`, `BusyError`, `ConfigFile`, `PortFile`, `Tilde`, `ExpandTilde`, `Health`, `HealthPath`,
      `AllowedHost`.
  - [ ] `"port": "pending"` instead of `null` before the first start.
  - [ ] Save the port when it comes from `--listen` or `CINEMA_LISTEN`; the same for a data dir from
        `--data-dir` or `CINEMA_DATA_DIR`, or stop accepting it that way.
  - [ ] `whodis check` passes, before the first start and while it runs.
- [ ] **All three:** their own copy of `configfile` (`config version|update|path|template`), with its tests.
- [ ] **Bookshelf:** `whodis` instead of `serviceman-info` and `caddyman-info`.
- [ ] **Here, last:** remove `whodis.go`, `whodis_test.go`, `configfile/` and the README's "The Go module".
      Cinema and CaddyMan build from this folder through `replace` lines in `go.mod`, so doing it earlier breaks
      them. `ClientIP`, `Scheme` and `Listen` are used by nobody and can go with it.

## When moving things

- Keep the port's behaviour as it is: 10000–20000, claimed by binding, saved in `~/.local/state/<name>/port`,
  never changed afterwards, and a busy port is an error. A port that is already saved has to keep working, or
  Caddy's site points at the wrong one.
- Answering `whodis` stays read-only: it creates nothing and claims no port.
- Update what describes the module: the READMEs of ServiceMan, CaddyMan and Cinema, Cinema's `CLAUDE.md` and
  `Makefile`, and `~/ClaudeVM/home-arpa-services.md`.
