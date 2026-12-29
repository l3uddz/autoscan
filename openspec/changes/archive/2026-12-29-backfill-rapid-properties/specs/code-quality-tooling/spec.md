## ADDED Requirements

### Requirement: Property tests alongside mutation testing
The required PR build SHALL run 1,000 fresh cases per Rapid property across
all Go packages before the diff mutation check. Gremlins SHALL give the
baseline and each mutant the same generated inputs and disable writing
Rapid failure files.

#### Scenario: Missing or incomplete property tests
- **WHEN** a package has no `TestRapid` property or a selected test skips or runs too few cases
- **THEN** the required build fails and names the package

#### Scenario: An input exposes a defect outside the diff
- **WHEN** a generated property fails in any package
- **THEN** the required build fails and reports the failing input for replay

#### Scenario: A generated input kills a mutant
- **WHEN** a property fails only on a mutation
- **THEN** Gremlins counts the kill and leaves no failure example in the checkout
