## MODIFIED Requirements

### Requirement: Failure Backoff, Skip, and Set-Aside Rules
A target worker SHALL retry failed connections or deliveries with exponential backoff (15s doubling up to 1h), skip a scan on `autoscan.ErrNoLibrary` or `autoscan.ErrFolderMissing` without disconnecting or counting a rejection, and set aside a scan rejected 5 consecutive times by an available target (at most once between two successful deliveries, never for `autoscan.ErrTargetUnavailable`).

#### Scenario: Folder outside target libraries is skipped
- **WHEN** `target.Scan` returns `autoscan.ErrNoLibrary` or `autoscan.ErrFolderMissing`
- **THEN** the delivery is removed, `ScansSkipped` increments, the target client remains connected, and the target's `last_error` is preserved

#### Scenario: Poison scan set aside after 5 rejections
- **WHEN** an available target rejects the same scan revision 5 times in a row with a non-unavailable error and no scan has been set aside since the last success
- **THEN** the delivery is dropped without incrementing `ScansProcessed` and delivery moves on to the next scan
