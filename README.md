# whodis

A small Go library that lets a server describe itself, so the tools that install it don't need to be
told anything about it.

Run `<binary> whodis` and the server prints one JSON object (its name, port, health check, config and data
paths, and how it should sit behind the reverse proxy) and exits. A setup tool reads that and writes the
systemd unit or the reverse-proxy (Caddy) site by itself. Adding a new server then means building and
installing it, with no per-app configuration to write by hand.

The library covers both sides of that exchange, plus the small things every such server needs: picking and
keeping a port, a health endpoint, and safe handling of requests that come through the reverse proxy. It
uses the standard library only.

## Install

```
go get github.com/ObjectiveProver/whodis
```

Requires Go 1.24 or later.

## Input and output

**Input:** the subcommand `whodis`, with no other arguments and nothing on stdin.

**Output:** one JSON object on stdout, exit status 0. Here, and in the examples below, `cinema` is an
example service (a made-up media server), not part of whodis:

```json
{
  "whodis": 1,
  "name": "cinema",
  "description": "Cinema media server",
  "args": [],
  "port": 10000,
  "health_path": "/health",
  "config_path": "~/.config/cinema/config.json",
  "port_file": "~/.local/state/cinema/port",
  "data_dir": "/srv/services/cinema",
  "env_file": null,
  "proxy": {"https": true, "password": true, "redirect_root": ""}
}
```

| Key | Meaning |
|---|---|
| `whodis` | Format version (currently 1). |
| `name` | The binary's name; also used for the systemd unit and the site (`<name>.home.arpa`). |
| `description` | One line for humans. |
| `args` | Arguments that follow the binary in `ExecStart=`. |
| `port` | The port on 127.0.0.1; `null` until the server's first start has picked one. |
| `health_path` | `GET` here answers 200 when the server is up. |
| `config_path` | The server's config file. |
| `port_file` | Where the server saved its port. |
| `data_dir` | Where the server keeps its data; `null` if it keeps none. |
| `env_file` | Its secrets file (e.g. `~/.secrets/cinema.env` for the example `cinema` service); `null` if it has none. |
| `proxy` | Suggestions for the reverse-proxy site: serve over HTTPS, require a password, and where to redirect `/` (`""` for no redirect). |

Answering `whodis` has no side effects: the server creates no directory, claims no port, and answers well
within 3 seconds. Tools should ask again whenever the binary, the config file or the port file changes.

## Using it in a server

The example `cinema` service, as a minimal server:

```go
package main

import (
	"log"
	"net/http"
	"os"

	"github.com/ObjectiveProver/whodis"
)

func main() {
	portFile, _ := whodis.PortFile("cinema")     // ~/.local/state/cinema/port
	configFile, _ := whodis.ConfigFile("cinema") // ~/.config/cinema/config.json

	if len(os.Args) > 1 && os.Args[1] == whodis.Command {
		info := whodis.Info{
			Name:        "cinema",
			Description: "Cinema media server",
			HealthPath:  whodis.HealthPath,
			ConfigPath:  whodis.Tilde(configFile),
			PortFile:    whodis.Tilde(portFile),
			Proxy:       whodis.Proxy{HTTPS: true, Password: true},
		}
		if p, err := whodis.ReadPort(portFile); err == nil && p > 0 {
			info.Port = &p
		}
		if err := info.Write(os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}

	ln, err := whodis.Listen(portFile) // claims a port on first start, reuses it after
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", whodis.Health)
	log.Fatal(http.Serve(ln, mux))
}
```

What the server side gets:

- `Info.Write` prints the answer to `whodis`.
- `Listen(portFile)` binds 127.0.0.1. On the first start it takes the first free port from 10000 to 20000
  and saves it; later starts reuse the saved port, and fail with a clear error if it's taken rather than
  silently moving (the proxy site points at it).
- `Health` answers `GET /health` with 200 `ok`. Mount it outside any login.
- `AllowedHost(r.Host)` accepts localhost, loopback IPs and `*.home.arpa`, for servers that refuse other
  Host headers to block DNS rebinding.
- `ClientIP(r)` and `Scheme(r)` read `X-Forwarded-For` / `X-Forwarded-Proto`, trusting them only from
  127.0.0.1, where the reverse proxy runs.
- `configfile.Command` implements `<binary> config version|update|path|template`. `update` adds fields
  that are new in the embedded template to an existing config without touching anything already there.

## Using it in a tool

A tool asking the example `cinema` service about itself:

```go
bin := "/home/me/.local/bin/cinema"
info, err := whodis.Query(bin)
if errors.Is(err, whodis.ErrUnsupported) {
	return nil // not a whodis server: leave it alone
}
if err != nil {
	return err // it didn't answer within 3 seconds
}
fmt.Println(info.ExecStart(bin)) // for ExecStart=
fmt.Println(info.Upstream())     // 127.0.0.1:10000, for reverse_proxy
fmt.Println(info.HealthURL())    // http://127.0.0.1:10000/health
```

- `Query` runs the binary only if the file contains the word `whodis`, so an unrelated program is never
  started with an argument it doesn't understand. It gives up after 3 seconds.
- `Cache` remembers answers and re-asks only when the binary, its config file or its port file changes.
  The zero value is ready to use.

## Rules for a server

These are what the tools expect from anything that answers `whodis`:

- One static binary (`CGO_ENABLED=0`), built elsewhere and installed as `~/.local/bin/<name>`. The
  machine it runs on needs no build tools.
- Listens on 127.0.0.1 only, plain HTTP; the reverse proxy terminates TLS.
- Files: config `~/.config/<name>/config.json`, port `~/.local/state/<name>/port`, secrets
  `~/.secrets/<name>.env`, data `/srv/services/<name>/`, logs to stdout/stderr.
- Creates every directory it uses when it starts, and uses absolute paths only: the working directory may
  be `/` if the data dir didn't exist yet.
- Makefile targets `build`, `install`, `uninstall`, `clean`. `install` only copies what `build` made; it
  installs the config template if there is no config, and otherwise offers to update it
  (`<name> config update`), keep it, or replace it after a timestamped backup.

## Development

```
make test    # go vet + go test
```

## License

BSD 2-Clause. See [LICENSE](LICENSE).
