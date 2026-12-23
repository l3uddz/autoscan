# Design

The facts about Silo come from its source at commit `e9610c4`.

## Missing folder

`POST /api/v2/scan` answers 400 for a path that does not exist. A retry cannot help, so autoscan would try 5 times and set the scan aside, and Silo would keep the deleted item until its next library scan.

The target does the same as the Jellyfin handler of Silo (`internal/jellycompat/handlers_autoscan.go`): it scans the parent folder, and it drops the scan if the parent is the library root or does not exist either. It goes up one level only. A higher folder can hold a large part of the library.

The target decides this for each library, because the parent can be the root of one library and a normal folder of another.

### How the target recognizes a missing folder

Silo uses the status 400 and the problem type `malformed_request` for several causes. Only `detail` tells them apart, so the target compares it with `Path does not exist`.

- The documentation of Silo says that `detail` is not for control flow. If Silo changes the text, the fallback stops, and the scan is retried and set aside with an error in the log. No wrong scan starts.
- A fallback for every 400 was rejected. It would hide a permission problem behind a successful scan of the parent folder.

### Dropped scans

A dropped scan is no `ErrNoLibrary`, because the folder is in a library. `media.Target` logs a warning and returns nil, so the processor counts the scan as processed and the target stays healthy. A new processor result was rejected, because only this target needs it.

A folder also looks missing if the storage of the Silo server is not mounted. The scan is then lost, as it is with the Jellyfin handler of Silo. Anchor files cover this case.

## Disabled libraries

Silo answers 409 for a disabled library. The target leaves these libraries out of the list, so a folder in them gives `ErrNoLibrary`. If an administrator disables a library later, the first 409 resets the client. The next connection reads the list again.

## Several libraries

The target sends `library_id` and `path` for each matching library. With `path` only, Silo rejects a path that is in several libraries. Silo merges requests for the same scope, so a retry after a partial failure does no harm.

## Availability

`GET /api/v2/scan/capabilities` needs the same admin rights as a scan and reports whether a scanner exists. Any state other than `available` means that the target is unavailable, so the scans stay queued.

## Token

Silo reads the `token` query parameter if the `Authorization` header has no bearer token. The target uses it only for a URL with `user:password@`, as the Jellyfin target does with `ApiKey`.
