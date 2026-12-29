## MODIFIED Requirements

### Requirement: Silo Scan of a Missing Folder
If Silo reports that the scan folder does not exist, the Silo target SHALL request one scan of the parent folder in the same library. If the parent folder is a library root or does not exist, the target SHALL request no other scan for that library. If no library has a folder to scan, the target SHALL return `autoscan.ErrFolderMissing`. For any other rejection, the target SHALL return an error that contains the reason that Silo gives, without the token and the password of the target URL.

#### Scenario: Deleted season
- **WHEN** Silo reports that `/mnt/tv/Show/Season 1` does not exist, `/mnt/tv/Show` exists, and `/mnt/tv` is the library root
- **THEN** the target requests a scan of `/mnt/tv/Show`

#### Scenario: Deletion directly below a library root
- **WHEN** Silo reports that `/mnt/tv/Show` does not exist and `/mnt/tv` is the library root
- **THEN** the target requests no scan of `/mnt/tv` and returns `autoscan.ErrFolderMissing`

#### Scenario: Folder without read permission
- **WHEN** Silo rejects a scan with HTTP 400 for a cause other than a missing path
- **THEN** the target requests no scan of the parent folder and returns an error that does not wrap `autoscan.ErrTargetUnavailable`

#### Scenario: Reason repeats a credential
- **WHEN** the reason of a rejected request contains the token or the URL password, also in URL-encoded form
- **THEN** the error contains `xxxxx` instead of the credential

#### Scenario: One credential contains the other
- **WHEN** a Silo rejection repeats the proxy password and the token, and one contains the other
- **THEN** the error replaces each entire credential with `xxxxx` without leaving a prefix or suffix
