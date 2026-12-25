// Story: the CI chunk shows that a failing unit test turns the gate workflow red.
// Deliberately broken; reverted in the next commit.
package domain

import "testing"

func TestCIRedOnPurpose(t *testing.T) { t.Fatal("deliberately failing unit test (CI chunk, acceptance 3)") }
