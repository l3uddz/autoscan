## ADDED Requirements

### Requirement: Mutation testing on pull requests
The required build for each PR into `master` SHALL run `mise run mutation` before packaging, comparing the checkout with the PR base commit. Locally the task SHALL compare against the merge base with `origin/master` unless `BASE` supplies another revision.

#### Scenario: Changed Go code contains a test gap
- **WHEN** a mutation on a changed line survives or no test covers it
- **THEN** the task fails and reports the affected line

#### Scenario: No production Go code changed
- **WHEN** a PR changes only documentation
- **THEN** the mutation check succeeds without evaluating mutations in unchanged code

### Requirement: Full and focused mutation checks
The project SHALL provide `mise run mutation:full` to check all packages or the packages supplied after `--`. Both mutation tasks SHALL enable every mutator from the pinned tool and require 100% test efficacy and 100% mutant coverage.

#### Scenario: A test for unchanged code is weakened
- **WHEN** the weakened test lets a mutation survive in an unchanged package
- **THEN** both the full run and a run targeting that package fail

#### Scenario: A mutation causes a hang
- **WHEN** a mutant times out
- **THEN** the tool retries it in isolation and reports any repeated timeout separately from the scores
