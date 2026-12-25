# The whodis contract

**Version 1.1** (2026-12-25)

A service that follows this contract answers `<binary> whodis` with one JSON object describing itself. Tools
read that answer to set the service up without being told anything about it: ServiceMan writes its systemd
unit and checks its health, and CaddyMan writes its reverse-proxy site.

This document defines the command and its answer, not an implementation. Each service produces the answer in
whatever language and way suits it, and each tool reads it with its own code.

The service owns its information. It decides its port, paths and settings, and `whodis` only reports them.
How it picks a port, where it keeps its files, and how it is built and installed are outside this contract.

**Must** marks a requirement; **should** marks a recommendation. The *service* is the program that answers;
the *consumer* is the tool that asks.

## The command

```
<binary> whodis
```

`whodis` is the only argument, and nothing is sent on stdin. The service:

1. **Must** print exactly one JSON object (UTF-8) on stdout and exit with status 0. Nothing else goes to
   stdout; warnings and logs go to stderr.
2. **Must** exit with a non-zero status, and an explanation on stderr, if it can't give a correct answer, for
   example because its config file can't be read. It doesn't guess.
3. **Must** answer within 3 seconds, and should take far less. It doesn't wait on the network.
4. **Must** only read. It creates no file or directory, claims no port, and doesn't start the service.
5. **Must** answer in any state: before the first start, while the service is running, and while it is stopped.
6. **Must** contain the text `whodis`, as plain contiguous bytes, in the executable file itself. Consumers
   look for it before running anything, so that they never start an unrelated program with an argument it
   doesn't know. A compressed executable may fail this.
7. **Must** be the program that the unit's `ExecStart=` runs. A service started as `bun run server.ts` can't be
   asked, because the consumer would be asking `bun`.

### What the answer may depend on

Consumers run the command from their own environment, without the unit's arguments, environment file or
working directory. They also remember the answer, and ask again only when one of these files changes:

- the executable
- the file named by `config_path`
- the file named by `port_file`

So everything in the answer **must** come from those three files or from fixed defaults, which may be relative
to the user's home or XDG directories.

The command can't see a value that the service gets anywhere else, such as from an argument or an environment
variable set in its unit. If a value in the answer can also be set that way, the service **must**, when it
starts, save the value it is using in the file named by `config_path` or `port_file`, and report the saved
one. Until then the value is [`"pending"`](#values-that-arent-defined-yet).

## The answer

An example, for a made-up service called `cinema`:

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
  "proxy": {
    "https": true,
    "password": true,
    "redirect_root": ""
  }
}
```

Every key **must** be present, with the type given here. A key that doesn't apply takes the "none" value from
the table; it is never left out. A value that exists but isn't defined yet is
[`"pending"`](#values-that-arent-defined-yet), which is not the same as none.

| Key | Type | None | Meaning |
|---|---|---|---|
| `whodis` | integer | – | The contract's major version: `1`. |
| `name` | string | – | The service's name, the same as its executable's file name. |
| `description` | string | – | One line for people. |
| `args` | array of strings | `[]` | The arguments that start the service, after the executable. |
| `port` | integer or `"pending"` | – | The TCP port the service listens on, on 127.0.0.1. |
| `health_path` | string | – | The path of the health check. |
| `config_path` | string | `""` | The config file. |
| `port_file` | string | `""` | The file that holds the port, if it isn't the config file. |
| `data_dir` | string, null or `"pending"` | `null` | The directory where the service keeps its data. |
| `env_file` | string, null or `"pending"` | `null` | The secrets file, in systemd's `EnvironmentFile=` format. |
| `proxy` | object | – | Suggestions for the reverse-proxy site. |
| `proxy.https` | boolean | – | Serve the site over HTTPS. |
| `proxy.password` | boolean | – | Have the proxy ask for a password before anything reaches the service. |
| `proxy.redirect_root` | string | `""` | Where to redirect requests for exactly `/`. |

### Details

- **`name`** becomes the first part of the site's address (`cinema` → `cinema.home.arpa`), so it **must** be a
  valid DNS label: lowercase letters, digits and inner dashes, 63 characters at most.
- **`args`** holds one argument per element, exactly as the service should receive it. The consumer does any
  quoting that systemd needs.
- **`port`** is from 1 to 65535, or `"pending"` until the service has one. It is never `null`, since every
  service has a port sooner or later. It **must** be the port the service is using, or will use the next time
  it starts. It **must not** change without the user asking for it, because a proxy site already written
  points at the old one. The service speaks plain HTTP on this port; TLS is the proxy's job.
- **`health_path`** starts with `/`; `/health` is recommended. While the service is up, `GET` on
  `http://127.0.0.1:<port><health_path>` **must** answer 200 without a login or a redirect.
- **Paths** (`config_path`, `port_file`, `data_dir`, `env_file`) are absolute, or start with `~/` for the home
  directory of the user running the service. They contain no variables such as `$HOME` or `%h`. The files don't
  have to exist yet.
- **`data_dir`** is used for the unit's `WorkingDirectory=` and `RequiresMountsFor=`, so the service starts once
  the disk that holds it is mounted. The service **must** create the directory when it starts if it's
  missing, and **must not** rely on its working directory, which may be `/` until then.
- **`env_file`** is only the path. The answer **must not** contain passwords, keys or other secrets.
- **`proxy`** values are suggestions, and the user can choose otherwise. `redirect_root` is a path starting
  with `/`, other than `/` itself, or a full URL, without spaces or quotes.

### Values that aren't defined yet

Some values exist only once the service has run, such as a port picked on the first start. The service **must**
say so instead of leaving the consumer to guess: the key's value is the string `"pending"`.

```json
{
  "port": "pending",
  "data_dir": null
}
```

Here the port will be defined later, while the service has no data directory at all.

- Only `port`, `data_dir` and `env_file` can be `"pending"`. The other keys are always known; in particular,
  `config_path` and `port_file` tell the consumer which files to watch.
- When the value is defined, the file named by `config_path` or `port_file` **must** change, since that is what
  makes consumers ask again. So those two can't both be `""` while something is pending.

### Other keys

A service **must not** add keys of its own, since a later version could give the same key another meaning.

## Rules for consumers

A consumer:

1. **Must** check that the executable contains the text `whodis` before running it, and leave it alone if not.
2. **Must** stop waiting after 3 seconds. No answer in time is a temporary failure, so it can ask again.
3. **Must** treat a non-zero exit status, output that isn't one JSON object, or a missing `whodis` key as "this
   program doesn't support whodis", not as an error in the consumer.
4. **Must** check the `whodis` number and use only answers of a major version it knows.
5. **Must** ignore keys it doesn't know, and accept that keys added after 1.0 may be missing.
6. **Must** connect to `127.0.0.1`, never `localhost`, which can resolve to `::1` first.
7. **Must** treat `"pending"` as "not defined yet", never as a value (such as a path) or as "none". It doesn't
   assume a value, and asks again later.
8. May remember an answer while the three files listed above are unchanged since it asked, including one that
   didn't exist and still doesn't. If one of them changed while the service was answering, the answer may be
   older than the file, so the consumer asks again.
9. **Must not** remember for more than 30 seconds that a program it ran gave no usable answer (rule 3). The
   cause can pass, such as a config file that can't be read, and without an answer the consumer doesn't know
   which files to watch. That an executable doesn't contain the text `whodis` can be remembered until the
   executable changes.

## Checking a service

`whodis check <service>`, built from `cmd/whodis` in this repository, asks a service about itself and reports
every rule here that it breaks, as far as that can be seen from outside.

For the answer's shape alone, `jq` is enough. This prints `true` if the answer has the right shape. Anything
else, including a `jq` error, means it doesn't:

```sh
<binary> whodis | jq -e '
  def path: startswith("/") or startswith("~/");
  .whodis == 1
  and (.name | test("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$"))
  and (.description | type == "string" and (contains("\n") | not))
  and (.args | type == "array" and all(.[]; type == "string"))
  and (.port | . == "pending" or (type == "number" and . == floor and . >= 1 and . <= 65535))
  and (.health_path | startswith("/"))
  and (.config_path | . == "" or path)
  and (.port_file | . == "" or path)
  and has("data_dir") and (.data_dir | . == null or . == "pending" or path)
  and has("env_file") and (.env_file | . == null or . == "pending" or path)
  and (all(.port, .data_dir, .env_file; . != "pending") or .config_path != "" or .port_file != "")
  and (.proxy.https | type == "boolean")
  and (.proxy.password | type == "boolean")
  and (.proxy.redirect_root | . == "" or (test("^/.|://") and (test("[ \t\"]") | not)))'
```

That doesn't check behaviour. Each service should also have tests showing that:

- with an empty home directory, the command succeeds, nothing is created, and every value that the first
  start defines is `"pending"`
- once the service has started, the answer gives those values, including any that came from an argument or an
  environment variable
- `grep -q whodis <binary>` succeeds on the built executable
- the health check answers 200 while the service runs

## Versions

The contract's version is `MAJOR.MINOR`. The `whodis` key carries only the major number.

- **Minor** (1.0 → 1.1): existing services and consumers keep working unchanged. For example, a new key that
  services may leave out, or a clearer explanation.
- **Major** (1.x → 2.0): something existing would break. For example, a key is removed or renamed, changes type
  or meaning, or becomes required, or the command itself changes. Consumers should accept the old and the new
  major version until every service has moved.

Every change to this document that affects services or consumers raises the version and adds a line here.

| Version | Date | Changes |
|---|---|---|
| 1.0 | 2026-12-22 | First written contract. It replaces the whodis Go library and keeps its format, except that values that aren't defined yet are `"pending"`, where the library had `"port": null`. |
| 1.1 | 2026-12-25 | Rules for consumers: a failed answer is remembered for 30 seconds at most (rule 9), and an answer isn't remembered if a file it depends on changed meanwhile (rule 8). Nothing changes for services. |
