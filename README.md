# whodis

A contract that lets a service describe itself, so the tools that install it don't need to be told anything
about it.

Run `<binary> whodis` and the service prints one JSON object (its name, port, health check, config and data
paths, and how it should sit behind the reverse proxy) and exits. A tool reads that and writes the systemd unit
or the reverse-proxy (Caddy) site by itself. Adding a new service then means building and installing it, with no
per-app configuration to write by hand.

```json
{
  "whodis": 1,
  "name": "cinema",
  "description": "Cinema media server",
  "args": [],
  "port": "pending",
  "health_path": "/health",
  "config_path": "~/.config/cinema/config.json",
  "port_file": "~/.local/state/cinema/port",
  "data_dir": "/srv/services/cinema",
  "env_file": null,
  "proxy": {"https": true, "password": true, "redirect_root": ""}
}
```

This repository has two things:

- **[CONTRACT.md](CONTRACT.md)**, the specification: what a service must answer, and how a tool must read it.
  There is no library to import. Each service and tool implements the contract on its own, in whatever way
  suits it.
- **`whodis check`**, a program that tells whether a service follows the contract.

## Checking a service

```
make build      # makes ./whodis, a static binary; needs Go 1.24 or later
make install    # copies it to ~/.local/bin; needs only make
whodis check cinema
```

The service is the path of its executable, or a name to look for on PATH and in `~/.local/bin`. Each line of the
report starts with one of these:

| | |
|---|---|
| `ok` | Follows the contract. |
| `FAIL` | Breaks a rule. |
| `warn` | Goes against a recommendation. |
| `wait` | The service says this value isn't defined yet (`"pending"`), such as a port picked on the first start. |
| `skip` | Couldn't be checked now. |

The exit status is 0 if the service follows the contract, 1 if it doesn't, and 2 if it couldn't be checked.

The service is asked with `cinema whodis`, first in an empty temporary home and then in the user's. It is never
started, and its health check is tried only if it is already running. So the checker can't see how the service
behaves when it starts, for example whether it saves a port that came from an environment variable. The contract
lists [what each service should test itself](CONTRACT.md#checking-a-service).

## The Go module

The Go package in this repository (`whodis.go` and `configfile/`) is the library that came before the contract.
It is only here until the programs that import it have their own code, and will then be removed. New
programs should not use it: it doesn't know `"pending"`, and rejects an answer that has it as the port.

## Development

```
make test    # go vet + go test
```

## License

BSD 2-Clause. See [LICENSE](LICENSE).
