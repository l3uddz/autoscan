# Autoscan

Autoscan replaces the default behavior of Plex and Emby for picking up file changes on the file system.
Autoscan integrates with Sonarr, Radarr, Readarr, and Lidarr.

Autoscan is a rewrite of the original [Plex Autoscan](https://github.com/l3uddz/plex_autoscan) in the Go language.
The rewrite has a more modular design that is easy to extend.

## Comparison to Plex Autoscan

Autoscan does not rely on manual trash deletion in Plex.
Thus, turn the `Empty trash automatically after every scan` setting in Plex back on.

Autoscan also adds these features to [Plex Autoscan](https://github.com/l3uddz/plex_autoscan):

- Autoscan supports Plex music libraries.
- Autoscan supports Emby, Jellyfin, and Silo.
- Autoscan can send _scans_ to multiple Plex, Emby, Jellyfin, and Silo servers.

## Installing autoscan

Each official release has [pre-compiled binaries](https://github.com/l3uddz/autoscan/releases/latest) for Linux and macOS.
A [Docker image](#docker) is also available.

You can also build the Autoscan binary yourself.
Before you build it, make sure that your machine runs Linux, macOS, or WSL2.
Also make sure that [Go](https://golang.org/doc/install) 1.27 or later is installed.

To build the binary, do these steps in a terminal:

1. Clone this repository.
2. Go to the root directory of the repository.
3. Run `go build -o autoscan ./cmd/autoscan`.

The build makes a binary with the name `autoscan` in the root directory of the project.
To start Autoscan, run `./autoscan`.

If you use [mise](https://mise.jdx.dev), you do not need to install Go yourself.
Run `mise install` in the root directory of the repository to install the Go version from `mise.toml`.
Then run `mise run build`.
This build puts the binary in `dist/autoscan_<os>_<arch>/autoscan`.
To make Autoscan available from all directories, move the binary to `/bin` or `/usr/local/bin`.

To debug Autoscan, add the `-v` flag for debug mode.
For more detail about the internal behavior, add the `-vv` flag for trace mode.
Autoscan creates new log files (`activity.log`) with mode `0600` (owner read/write only). On rotation, it creates the replacement using the existing log file's mode, subject to the process `umask`.

## Overview

Autoscan has three modules:

- Triggers
- Processor
- Targets

### Rewriting paths

Triggers, targets, and the processor can each see a file at a different path.
For example, some of them run in Docker containers and others run on the host operating system (OS).

Rewrite rules solve this problem.
A trigger rule translates a path from the view of the trigger to the view of Autoscan.
A target rule translates a path from the view of Autoscan to the view of the target.

Before you begin, make sure that you understand regular expressions. \
Also make sure that you understand capture groups, because the `to` field uses them.

Triggers can receive paths from any source, for example a remote server, a Docker container, or the local file system.
You can set the `rewrite` field for each trigger.
This field can contain multiple rules.
Start each rule with a `-`.
The `from` field is a regular expression (regexp) that matches the path as the trigger sees it.
The `to` field converts that path into a path that is local to Autoscan.
After the rewrite, each folder of a webhook trigger must be an absolute path, such as `/mnt/tv`, `C:\TV`, or `\\server\tv`.
A Windows drive letter needs a separator after the colon: `C:TV` and `C:` are relative paths.
If a folder is still relative, the trigger responds with 400 Bad Request and queues no scan for that request.

Targets work the other way around.
A target converts the path that is local to Autoscan into a path that the target understands.
The target can be a Docker container, a remote server, or a different system.
The `from` field is a regexp that matches the path as Autoscan sees it.
The `to` field converts that path into a path that is local to the target.

All three modules must have access to each file.
A file from a trigger must be available to the processor and to all targets.

#### Simple example

This example uses this setup:

- Sonarr runs in a Docker container. The same example works for Lidarr, Radarr, and Readarr.
- Autoscan runs on the host OS, not in a container.
- Plex runs in a Docker container.

The configuration below only defines rewrite rules. Do not use it as it is.

```yaml
triggers:
  sonarr:
    - rewrite:
        # /tv contains folders with tv shows
        # This path is used within the Sonarr Docker container
        - from: /tv/

          # /mnt/unionfs/Media/TV links to the same folder, though from the host OS
          # This folder is accessed by Autoscan
          to: /mnt/unionfs/Media/TV/

targets:
  plex:
    - rewrite:
        # Same folder as above, accessible by Autoscan.
        # Note how we strip the "TV" part,
        # as we want both Movies and TV.
        - from: /mnt/unionfs/Media/

          # This path is used within the Plex Docker container
          to: /data/
```

This is the journey of the path `/tv/Westworld/Season 1/s01e01.mkv` from Sonarr:

1. The Sonarr trigger takes the folder of the file, `/tv/Westworld/Season 1`.
2. The trigger translates the folder to a path that is local to Autoscan. \
   `/mnt/unionfs/Media/TV/Westworld/Season 1`
3. Autoscan adds the folder to its datastore.
4. Autoscan translates its own path to a path that is local to Plex. \
   `/data/TV/Westworld/Season 1`

## Triggers

Triggers are the input of Autoscan.
They translate incoming data into a common data format, the Scan.
A Scan is a folder path with a priority.

Autoscan supports these triggers:

- Inotify: This trigger listens for changes on the file system. \
  If a new directory appears in a watched path, for example because you moved it there, the trigger watches it. \
  If the new directory or one of its subdirectories contains a file, the trigger also scans the new directory. \
  An empty new directory gets no scan. \
  It keeps pending scans in memory until the processor accepts them. \
  Each watched path starts on its own. If a path is missing or Autoscan cannot watch it, Autoscan logs an error and tries again. The delay starts at 5 seconds and doubles after each failure, up to 5 minutes. The other paths continue. If a watched path is removed or renamed later, Autoscan tries again in the same way until the path exists. \
  If Autoscan cannot read or watch a directory below a watched path, it logs a warning and skips that directory. \
  If a watched path is a mount point, mount it before Autoscan starts. Autoscan cannot see that the mount came up later, because it already watches the empty directory below the mount. \
  The retry delay starts at one second and doubles after each failed retry, up to one minute. \
  Do not use this trigger on top of RClone mounts. \
  _This trigger can still contain bugs._

- Manual: This trigger scans a path that you send to it.

- The -arrs: Lidarr, Sonarr, Radarr, and Readarr. \
  These triggers receive webhooks from Lidarr, Sonarr, Radarr, and Readarr.

All triggers support these features:

- Trigger-wide priority: The processor processes higher priorities sooner. \
  _The default priority is 0._

- Rewrite rules based on regular expressions: These rules translate a path from the trigger to a path on the local file system. \
  _The paths can be identical on the trigger and on the local file system. In that case, you do not need the `rewrite` field._

- Trigger log level: The `verbosity` field sets the log level of the trigger, for example `trace`, `debug`, `info`, `warn`, or `error`. \
  _If you do not set the field, or if the value is not a valid level, the trigger uses the global log level._

### Manual

You can open `/triggers/manual` in a browser to submit requests manually.

Autoscan also has a `manual` webhook for custom scripts and for software that Autoscan does not support directly.
The manual endpoint is at `/triggers/manual`.

The manual endpoint accepts one or more directory paths.
Give each path in a `dir` query parameter.
An empty `dir` value returns 400 Bad Request.
If the configuration file sets a username and a password in the `authentication` option, the manual webhook uses basic authentication.
The other webhooks use the same authentication.

URL template: `POST /triggers/manual?dir=$path1&dir=$path2`

The following curl command asks Autoscan to scan the directories `/test/one` and `/test/two`:

```bash
curl --request POST \
  --url 'http://localhost:3030/triggers/manual?dir=%2Ftest%2Fone&dir=%2Ftest%2Ftwo' \
  --header 'Authorization: Basic aGVsbG8gdGhlcmU6Z2VuZXJhbCBrZW5vYmk='
```

### The -arrs

You can configure more than one HTTP trigger of the same type.
In that case, each trigger MUST have a `name` field with a unique value.
Autoscan uses the name to create the route `/triggers/:name`.
All -arr triggers share these routes, so a name must be unique across Lidarr, Radarr, Readarr, and Sonarr.
Only one -arr trigger can omit the name. Its route is `/triggers/`.
A name cannot be `manual`, start with `manual/`, or start with `/`, because the manual trigger and route table reserve those paths.
A name cannot contain `{`, `}`, or `*`.
Autoscan stops at startup if a name breaks these rules.

Autoscan provides these -arrs:

- Lidarr
- Radarr
- Readarr
- Sonarr

#### Connecting the -arrs

To add your webhook to Sonarr, Radarr, Readarr, or Lidarr, do these steps:

1. Open the `settings` page in Sonarr, Radarr, Readarr, or Lidarr.
2. Select the `connect` tab.
3. Click the large plus sign.
4. Select `webhook`.
5. Set the name to `Autoscan`, or to a different name that you prefer.
6. Select `On Import` and `On Upgrade`.
7. Set the URL to the Autoscan URL, followed by `/triggers/:name`. Here, `:name` is the name of the trigger in the Autoscan configuration.
8. Optional: Set the username and the password.

#### The latest events

Autoscan also supports these events in the latest versions of Radarr and Sonarr:

- `Rename`
- `On Movie Delete` and `On Series Delete`
- `On Movie File Delete` and `On Episode File Delete`

For a `Rename` event, Autoscan also scans the folder that each renamed file was in before the rename.

If Sonarr, Radarr, Readarr, or Lidarr runs on Windows, it sends paths such as `C:\TV\Show`.
Autoscan finds the folders in these paths and keeps their separators.
For example, a series folder of `\\nas/TV` and a relative file of `Season 1/episode.mkv` give `\\nas/TV/Season 1`.
A bare drive such as `C:` stays relative and needs a rewrite to an absolute path.
Write the `from` pattern of a rewrite rule for the same path form, for example `'^C:\\TV\\'` for `C:\TV\`.

If you select a different event in Sonarr, Radarr, Readarr, or Lidarr, for example `On Grab`, Autoscan accepts the webhook and does not start a scan.

We do not know for certain that these three events cover all possible file system changes.
If you need a scan for every file system change, also use the Inotify trigger.

#### Request limits

Autoscan reads at most 10 MiB of a Sonarr, Radarr, Readarr, or Lidarr webhook body.
If the body is larger than 10 MiB, Autoscan responds with 400 Bad Request and does not start a scan.
Normal -arr events are much smaller than this limit.

The Autoscan web server also closes a connection if a client does not send the request headers within 10 seconds.
It closes an idle keep-alive connection after 2 minutes.

#### Stopping Autoscan

When Autoscan gets SIGINT or SIGTERM after startup, it stops accepting requests and finishes the open requests.
It also stops scan delivery, stops the Inotify triggers, and flushes pending Inotify scans to the datastore.
Autoscan waits up to 8 seconds for open requests and background workers, and then exits.
A delivery that does not finish in that time stays queued, and Autoscan sends it after the next start.

### Configuration

This part of the `config.yml` file shows the possible configuration of the triggers.
You can combine the triggers in the way that you like:

```yaml
# Optionally, protect your webhooks with authentication
authentication:
  username: hello there
  password: general kenobi

# port for Autoscan webhooks to listen on
port: 3030

triggers:
  # The manual trigger is always enabled, the config only adjusts its priority and the rewrite rules.
  manual:
    priority: 5
    rewrite:
      - from: ^/Media/
        to: /mnt/unionfs/Media/

  inotify:
    - priority: 0

      # filter with regular expressions
      include:
        - ^/mnt/unionfs/Media/
      exclude:
        - '\.(srt|pdf)$'

      # rewrite inotify path to unified filesystem
      rewrite:
        - from: ^/mnt/local/Media/
          to: /mnt/unionfs/Media/

      # local filesystem paths to monitor
      paths:
        - path: /mnt/local/Media

  lidarr:
    - name: lidarr # /triggers/lidarr
      priority: 1

  radarr:
    - name: radarr # /triggers/radarr
      priority: 2
    - name: radarr4k # /triggers/radarr4k
      priority: 5

  readarr:
    - name: readarr # /triggers/readarr
      priority: 1

  sonarr:
    - name: sonarr-docker # /triggers/sonarr-docker
      priority: 2

      # Log the events of this trigger at debug level.
      verbosity: debug

      # Rewrite the path from within the container
      # to your local filesystem.
      rewrite:
        - from: /tv/
          to: /mnt/unionfs/Media/TV/
```

## Processor

Triggers send the Scans that they receive to the processor.
The processor then saves the Scans to its datastore.

_The processor uses SQLite as its datastore._

If another program, such as the `sqlite3` shell or a backup tool, holds a lock on the database, Autoscan waits up to 5 seconds for it.
Autoscan stops at startup if it cannot open the database file.

In a separate process, the processor selects Scans from the datastore.
It always groups the files in the same folder together.
It waits until all files in that folder are older than the `minimum-age` value.
The default value is 10 minutes.

After the minimum age, each target receives its own request to scan the folder.
The `scan-delay` value sets the wait between successful requests to each target.
SQLite keeps each target's pending deliveries and retry schedule across restarts.
When you upgrade, each configured target receives the scans that are already in the queue.
If a trigger adds a new event for the folder during delivery, the processor keeps it queued for a follow-up scan.
The `minimum-age` delay starts again from the new event's timestamp.

### Anchor files

An anchor file is a file that shows that a remote mount is online.
You can define a list of `anchor files`.
The processor then does not call targets while a remote mount is offline.

Anchor files have no special properties and often have no content.
Autoscan only uses them to see whether a file exists on the file system.
Assume that you did not change an anchor file and the file is missing.
Then the remote mount is offline or the software has a problem.

If an anchor file is not available, the processor stops its operations until the file is available again.
A hung network mount can make the anchor check wait without end.
If the check does not finish within 10 seconds, the processor treats the anchor file as unavailable and tries again later.
All targets and `GET /status` share one anchor check, so only one check at a time waits on a hung mount.

If you merge multiple remote mounts with a tool such as [UnionFS](https://unionfs.filesystems.org) or [MergerFS](https://github.com/trapexit/mergerfs), use different anchor file names.
Each remote mount MUST have its own anchor file and its own name for that anchor file.
Also, give the merged path to the file, not the path on the remote mount.
This also shows whether the union software works correctly.

### Minimum age

Autoscan does not make sure that the files in scan requests from triggers exist on the file system.
To make sure that a file exists before it reaches the targets, set a minimum age.
The minimum age delays a Scan after a trigger adds it to the queue.
Then the processor sends the Scan to the targets.
The default minimum age is 10 minutes, which prevents common synchronization problems.

### Customising the processor

The processor lets you set the minimum age of a Scan.
You can also define a list of anchor files.

A part of the `config.yml` file:

```yaml
# override the minimum age to 30 minutes:
minimum-age: 30m

# override the delay between processed scans:
# defaults to 5 seconds
scan-delay: 15s

# override the interval scan stats are displayed:
# defaults to 1 hour / 0s to disable
scan-stats: 1m

# set multiple anchor files
anchors:
  - /mnt/unionfs/drive1.anchor
  - /mnt/unionfs/drive2.anchor
```

The `minimum-age`, `scan-delay`, and `scan-stats` fields take a string in this format:

- `1s` sets the value to 1 second.
- `5m` sets the value to 5 minutes.
- `1m30s` sets the value to 1 minute and 30 seconds.
- `1h` sets the value to 1 hour.

_Do not forget the `s`, `m`, or `h` suffix. Without a suffix, the time unit is nanoseconds._

At the interval that `scan-stats` sets, Autoscan prints this information:

- Scans processed: scans that no target needs any more, after each target received or skipped them
- Scans skipped: deliveries that a target skipped, because the folder is in no library of that target or no longer exists there
- Scans remaining

### Processor status

`GET /health` returns HTTP 200 when the HTTP server responds.
Use `GET /status` to inspect scan delivery.
If `authentication` sets both a username and a password, use the same Basic authentication as the webhooks for `/status`.

`GET /status` returns JSON with these fields.

| Field | Meaning |
| --- | --- |
| `can_deliver` | `true` if no shared blocker exists and at least one target is not waiting for a retry. |
| `blockers` | Reasons that affect all targets. Values include `anchor_unavailable`, `database_unavailable`, and `no_targets`. Autoscan also reports `anchor_unavailable` if the anchor check does not finish within two seconds, for example on a hung network mount. |
| `oldest_pending_scan_age_seconds` | Age of the oldest queued scan in whole seconds, or `null` if the queue is empty or unavailable. |
| `targets` | The status of each configured target. This list is empty if the database is unavailable. |
| `inotify` | For each Inotify trigger, its `id`, the number of configured paths (`paths`), and the number of paths that Autoscan watches (`watching`). This field does not change `can_deliver` or the status code. |

Each target has an `id`, a `pending` scan count, a `last_error`, and a `next_retry` time.
The `id` uses the target type and its position in that type's configuration list. For example, `plex-1` identifies the first Plex target.
`last_error` is a fixed message for the latest failure, or an empty string when no failure happened since the last successful scan delivery.
`next_retry` is the UTC time of the next retry, or `null` when the target is not waiting for a retry.
A shared blocker can delay delivery past that time.
A target keeps its `last_error` after its retry time passes, after a scan is set aside, and while its queue is empty, until a scan delivery succeeds.
The response excludes raw target errors, credentials, and file paths.

The endpoint returns HTTP 200 when `can_deliver` is `true` and HTTP 503 otherwise.
If every target is retrying, the endpoint returns HTTP 503 with an empty `blockers` list unless a shared blocker also exists.

## Targets

Targets are the final destination of Scans.
Autoscan waits up to 30 seconds for each request to a target and reads at most 10 MiB from a JSON response.
After the first failure at startup or during a scan, Autoscan retries that target after 15 seconds.
Each consecutive failure doubles that target's delay up to one hour.
Autoscan continues to retry every hour until the target recovers.

Other targets continue at their usual scan rate.
When a target recovers, Autoscan sends its pending scans at the usual rate.
A successful scan resets the retry delay.

A target can reject one scan while it accepts others, for example with 400 Bad Request.
If a target rejects the same scan 5 times in a row and the server stays available, Autoscan sets that scan aside for that target.
Autoscan logs an error with the folder and continues with the next scan.
An error that means that the target is unavailable, such as a timeout, 429 Too Many Requests, or 503 Service Unavailable, never sets a scan aside.
Autoscan sets aside at most one scan between two successful scans.
If the next scan also fails, Autoscan keeps it and retries the target as usual.
Each new event for a folder queues a scan for all configured targets.

Plex, Emby, Jellyfin, and Silo targets read the library list of the server when they connect.
If a scan folder is in no library, the target reads the list again, so it finds a library that you added later.
The target reads the list at most once a minute.
A folder that is still in no library after a new read does not cause another read for one hour.
The target then sends no scan for that folder.
Autoscan logs a warning, removes the delivery for that target, and counts it as skipped.
The skip keeps the last error of the target, which `/status` shows.

The URL of a target must start with `http://` or `https://` and contain a host.
It can contain a path, such as `https://domain.tld/plex` for a reverse proxy, and `user:password@` for Basic authentication.
It must not contain a query or a fragment, so put the token in the `token` field.
Autoscan checks the URL, the token, and the rewrite rules of each target at startup.
If a value cannot work, Autoscan stops with an error that names the target, such as `plex-2`.
A token cannot contain a quote or a control character.
Autoscan follows a redirect only to the same host and port with the same method.
It also follows a redirect from `http://` to `https://` on the same host, but not from `https://` to `http://`.
Any other redirect counts as an unavailable target, and the scans stay queued. In that case, set the URL to the address that answers.

Autoscan identifies a target by its type and full configured URL.
If several entries use the same type and URL, their order distinguishes them.
If you remove a target, Autoscan removes its pending deliveries.
If you add a target, it receives the scans still in the queue.

Autoscan supports these targets:

- Plex
- Emby
- Jellyfin
- Silo
- Autoscan

### Plex

Autoscan replaces the default behavior of Plex that updates the Plex library automatically.
Thus, turn off the `Update my library automatically` feature in Plex.

You can set up one or more Plex targets in the configuration:

```yaml
targets:
  plex:
    - url: https://plex.domain.tld # URL of your Plex server
      token: XXXX # Plex API Token
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Plex docker container (if applicable)
```

Take note of these fields in the configuration:

- URL. The URL can point to the Docker container directly, to localhost, or to a reverse proxy in front of Plex.
- Token. Autoscan needs a Plex API Token to make requests for you. [This article](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/) tells you how to find your token.
- Rewrite. Plex can run in a Docker container instead of on the host OS. Autoscan can also run in a Docker container. In both cases, you must rewrite the paths. For more information, read the [rewriting section](#rewriting-paths).

### Emby

Emby picks up file changes better than Plex does without extra configuration.
You can still use Autoscan for better performance.

You can set up one or more Emby targets in the configuration:

```yaml
targets:
  emby:
    - url: https://emby.domain.tld # URL of your Emby server
      token: XXXX # Emby API Token
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Emby docker container (if applicable)
```

- URL. The URL can point to the Docker container directly, to localhost, or to a reverse proxy in front of Emby.
  Autoscan sends every request below `/emby` on that URL, so the proxy must forward `/emby`.
- Token. Autoscan needs an Emby API Token to make requests for you. [This article](https://github.com/MediaBrowser/Emby/wiki/Api-Key-Authentication) tells you how to get a token. \
  _The article is a bit out of date._
- Rewrite. Emby can run in a Docker container instead of on the host OS. Autoscan can also run in a Docker container. In both cases, you must rewrite the paths. For more information, read the [rewriting section](#rewriting-paths).

### Jellyfin

Jellyfin picks up file changes better than Plex does without extra configuration.
You can still use Autoscan for better performance.

You can set up one or more Jellyfin targets in the configuration:

```yaml
targets:
  jellyfin:
    - url: https://jellyfin.domain.tld # URL of your Jellyfin server
      token: XXXX # Jellyfin API Token
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Jellyfin docker container (if applicable)
```

- URL. The URL can point to the Docker container directly, to localhost, or to a reverse proxy in front of Jellyfin.
- Token. We need a Jellyfin API Token to make requests on your behalf. To create one, open the Jellyfin dashboard, go to API Keys, and add a key. \
  Autoscan sends the token in the `Authorization: MediaBrowser Token="<token>"` header. Jellyfin 10.8 and later accept this header. Newer Jellyfin releases reject the legacy `X-Emby-Token` header by default. \
  If the URL contains `user:password@` for a reverse proxy with Basic authentication, autoscan uses the `Authorization` header for the proxy. In that case, autoscan sends the token in the `ApiKey` query parameter. Autoscan removes the token and the password from its logs. \
  If your proxy logs request URLs, configure it to remove the `ApiKey` parameter from its access log. Otherwise, the access log contains the token. To keep the token out of URLs, use a URL without `user:password@`, such as a direct internal Jellyfin URL.
- Rewrite. Jellyfin can run in a Docker container instead of on the host OS. Autoscan can also run in a Docker container. In both cases, you must rewrite the paths. For more information, read the [rewriting section](#rewriting-paths).

### Silo

Autoscan uses the API of [Silo](https://github.com/Silo-Server/silo-server) itself.
Thus, you do not need the Jellyfin compatibility server of Silo.

You can set up one or more Silo targets in the configuration:

```yaml
targets:
  silo:
    - url: https://silo.domain.tld # URL of your Silo server
      token: sa_XXXX # Silo admin API key
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Silo docker container (if applicable)
```

- URL. The URL can point to the Docker container directly, to localhost, or to a reverse proxy in front of Silo.
  Use the address of the Silo web interface, not the address of the Jellyfin compatibility server.
- Token. Autoscan needs an admin API key of Silo. To create one, open the Silo web interface, go to Settings > API Keys, and add a key. The key starts with `sa_`. \
  Autoscan sends the key in the `Authorization: Bearer <token>` header. \
  If the URL contains `user:password@` for a reverse proxy with Basic authentication, autoscan uses the `Authorization` header for the proxy. In that case, autoscan sends the key in the `token` query parameter. Autoscan masks both credentials in logs and error details, even when one contains the other. \
  If your proxy logs request URLs, configure it to remove the `token` parameter from its access log. Otherwise, the access log contains the key. To keep the key out of URLs, use a URL without `user:password@`, such as a direct internal Silo URL.
- Rewrite. Silo can run in a Docker container instead of on the host OS. Autoscan can also run in a Docker container. In both cases, you must rewrite the paths. For more information, read the [rewriting section](#rewriting-paths).

If a folder is in several Silo libraries, Autoscan scans it in each of them.
Autoscan leaves out the libraries that are disabled in Silo.
If the scan folder is the root folder of a library, Silo scans the full library.

Silo cannot scan a folder that no longer exists, such as a deleted season.
Autoscan then scans the parent folder instead, so that Silo finds the deletion.
If the parent folder is the root folder of a library, as for a deleted movie or show, Autoscan does not scan it, because one deletion would start a full library scan.
If the parent folder does not exist either, Silo has nothing to scan.
In both cases, Autoscan skips the scan like a scan of a folder in no library, and Silo finds the deletion in its next library scan.
A folder also looks deleted if the storage of the Silo server is not mounted. To hold scans while a mount is missing, use [anchor files](#anchor-files).

### Autoscan

You can also send scan requests to other instances of Autoscan.

```yaml
targets:
  autoscan:
    - url: https://autoscan.domain.tld # URL of Autoscan
      username: XXXX # Username for remote autoscan instance
      password: XXXX # Password for remote autoscan instance
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /mnt/nfs/Media/ # path accessible by the remote autoscan instance (if applicable)
```

## Full config file

This example combines the examples from the [triggers](#triggers), [processor](#processor), and [targets](#targets) sections.
A full configuration file can look like this:

```yaml
# <- processor ->

# override the minimum age to 30 minutes:
minimum-age: 30m

# set multiple anchor files
anchors:
  - /mnt/unionfs/drive1.anchor
  - /mnt/unionfs/drive2.anchor

# <- triggers ->

# Protect your webhooks with authentication
authentication:
  username: hello there
  password: general kenobi

# port for Autoscan webhooks to listen on
port: 3030

triggers:
  lidarr:
    - name: lidarr # /triggers/lidarr
      priority: 1

  radarr:
    - name: radarr # /triggers/radarr
      priority: 2
    - name: radarr4k # /triggers/radarr4k
      priority: 5

  readarr:
    - name: readarr # /triggers/readarr
      priority: 1

  sonarr:
    - name: sonarr-docker # /triggers/sonarr-docker
      priority: 2

      # Rewrite the path from within the container
      # to your local filesystem.
      rewrite:
        - from: /tv/
          to: /mnt/unionfs/Media/TV/

# <- targets ->

targets:
  plex:
    - url: https://plex.domain.tld # URL of your Plex server
      token: XXXX # Plex API Token
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Plex docker container (if applicable)

  emby:
    - url: https://emby.domain.tld # URL of your Emby server
      token: XXXX # Emby API Token
      rewrite:
        - from: /mnt/unionfs/Media/ # local file system
          to: /data/ # path accessible by the Emby docker container (if applicable)
```

## Other configuration options

```yaml
# Specify the port to listen on (3030 is the default when not specified)
port: 3030
```

```yaml
# Specify the host interface(s) to listen on (0.0.0.0 is the default when not specified)
host:
  - 127.0.0.1
  - 172.19.185.13
  - 192.168.0.1:5959
```

Autoscan uses the value of `port` for each host entry that has no port.
The port must be between 0 and 65535.
Write an IPv6 address with a port in brackets, such as `[::1]:5959`. Without a port, `::1` and `[::1]` both work.
You need the `host` field only to listen on more than one interface. If you set `host`, it must contain at least one address.

### Configuration checks

Autoscan checks the configuration at startup.
If a value cannot work, such as an invalid target URL, an empty `host` list, an empty inotify `path`, or a duplicate trigger name, Autoscan stops with an error.
If a value works but is likely a mistake, Autoscan logs a warning and starts. These values cause a warning:

- A negative `minimum-age`, `scan-delay`, or `scan-stats`.
- Only one of `username` and `password` in `authentication` or in an Autoscan target.
- A `verbosity` that is not a log level.
- An inotify trigger without `paths`.

## Other installation options

### Docker

Autoscan has a Docker image on [Docker Hub](https://hub.docker.com/r/l3uddz/autoscan).

Autoscan needs access to all files that pass between the triggers and the targets. \
_Mount the source directory into the container. For many users, this directory is `/mnt/unionfs`._

Make sure that these files are available in the Autoscan container.
The paths can differ between the triggers, Autoscan, and the targets.
In that case, you MUST use [rewrite rules](#rewriting-paths).
You can set these rules for each trigger and each target in the configuration file.

#### Version Tags

The Autoscan Docker image has different versions, which are available as tags.
The `latest` tag has the latest stable version.
The `master` tag and the pull request tags are under development.
Use them with caution.

|     Tag     | Description                                                                                                  |
| :---------: | ------------------------------------------------------------------------------------------------------------ |
|   latest    | Latest stable version from a tagged GitHub release                                                           |
| `<version>` | One tagged GitHub release, for example `1.5.2`                                                               |
|   master    | Most recent GitHub master commit                                                                             |
| `<branch>`  | An open pull request. Each character that a Docker tag does not allow, such as `/`, becomes `-`. If you delete the branch, CI removes the tag. |

#### Usage

```bash
docker run \
  --name=autoscan \
  --user=1000:1001 \
  -p 3030:3030 \
  -v "/opt/autoscan:/config" \
  -v "/mnt/unionfs:/mnt/unionfs:ro" \
  --restart=unless-stopped \
  -d l3uddz/autoscan
```

#### Parameters

The Autoscan Docker image supports these parameters.

|         Parameter         | Function                                                                       |
| :-----------------------: | ------------------------------------------------------------------------------ |
|      `-p 3030:3030`       | The port that the Autoscan webhook triggers use                                |
|   `--user 1000:1000`      | Run the Autoscan binary as an existing user and group on the host              |
| `-e AUTOSCAN_VERBOSITY=0` | The logging verbosity level of Autoscan (0 = info, 1 = debug, 2 = trace)       |
|       `-v /config`        | The configuration file and the database file of Autoscan                       |

The Autoscan configuration file `config.yml` can refer to other volumes.
You must also mount each of these volumes in the container.

If `/config/config.yml` is missing or empty, Autoscan waits for it and does not stop.
You can start the container first and then create the file.

#### Health check

The image has no shell and no `curl`, so the `autoscan` binary has its own health check.
`autoscan --healthcheck` sends `GET /health` to the Autoscan instance that uses the same configuration file, and then quits.
The image does not set a `HEALTHCHECK`. To use one, add it to your Compose file:

```yaml
services:
  autoscan:
    image: l3uddz/autoscan
    container_name: autoscan
    user: 1000:1001
    ports:
      - 3030:3030
    volumes:
      - /opt/autoscan:/config
      - /mnt/unionfs:/mnt/unionfs:ro
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "/app/autoscan", "--healthcheck"]
      interval: 30s
      timeout: 10s
      retries: 3
      start_period: 30s
```

| Exit code | Meaning |
| --- | --- |
| 0 | Each address that Autoscan listens on returns HTTP 200. The exit code is also 0 if the configuration file is missing or empty, because Autoscan then waits for the file. |
| Not 0 | An address refuses the connection, does not answer within five seconds, or returns another status. The exit code is also not 0 if Autoscan cannot read the configuration file or if the file is not valid. |

The check uses the `host` and `port` values of the configuration file, so you do not change it if you change the port.
It cannot check `port: 0`, because the operating system then selects the port.
It reads the file again each time. If you change `host` or `port`, restart Autoscan. Until then, the check uses the new values and can fail. A successful check does not prove that Autoscan uses the new values.

The check does not open the database or the log file, and it does not print values such as tokens from the configuration file.
It does not test the targets. For their state, use [`GET /status`](#processor-status).

### Unraid

This repository has an Unraid container template in [`unraid/autoscan.xml`](unraid/autoscan.xml).
The template sets the image, port 3030, the `/config` folder, a read-only `/media` folder, and the log verbosity.

The image has no PUID or PGID variables.
The template runs Autoscan as user 99 and group 100 (`nobody:users`) with `--user=99:100` in Extra Parameters.

To install Autoscan from the template, do these steps:

1. Open a terminal on the Unraid server.
2. Download the template:

   ```bash
   wget -O /boot/config/plugins/dockerMan/templates-user/my-autoscan.xml \
     https://raw.githubusercontent.com/l3uddz/autoscan/master/unraid/autoscan.xml
   ```

3. Create the configuration folder and give it to user 99 and group 100:

   ```bash
   mkdir -p /mnt/user/appdata/autoscan
   chown 99:100 /mnt/user/appdata/autoscan
   ```

4. Create `/mnt/user/appdata/autoscan/config.yml`. Start from the [full config file](#full-config-file) example. Configure at least one target, because the processor stops if no target exists. Change the example paths, such as `/mnt/unionfs/Media/`, to `/media` paths.
5. In the Unraid web interface, go to Docker and select Add Container.
6. In the Template list, select `autoscan`.
7. Change the Media path to the share that holds your media, then select Apply.

You can also do step 4 after you start the container.
Until `config.yml` exists and has content, Autoscan logs `Config is missing or empty, waiting for it` and checks again every 5 seconds.
When the file has content, Autoscan starts.

In `config.yml`, use the paths inside the Autoscan container, for example `/media/TV`.
If Sonarr, Plex, or another container sees a different path for the same files, add [rewrite rules](#rewriting-paths).
