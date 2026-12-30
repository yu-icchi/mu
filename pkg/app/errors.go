package app

import "errors"

var (
	errInitFailed         = errors.New("init failed")
	errPlanFailed         = errors.New("plan failed")
	errApplyFailed        = errors.New("apply failed")
	errNotFoundPlanFile   = errors.New("plan file is not found")
	errApprovalsRequired  = errors.New("approvals are required")
	errForceUnlockFailed  = errors.New("force unlock failed")
	errImportFailed       = errors.New("import failed")
	errStateRmFailed      = errors.New("state rm failed")
	errAlreadyLocked      = errors.New("already locked")
	errPanicOccurred      = errors.New("panic occurred")
	errMultipleLockLabels = errors.New("multiple lock labels")
	errInvalidForceUnlock = errors.New("invalid force unlock")
	errNotMergeable       = errors.New("the pull request cannot be merged")
	errNoWriteAccess      = errors.New("write access is required")
	errOutdatedCheckout   = errors.New("the latest commit is not checked out")
	errOutdatedPlan       = errors.New("the base branch changed the project after the plan")
	errNoDefaultConfig    = errors.New("the default branch has no config file")
	errConfigOutsideRepo  = errors.New("the config file is outside the repository")
	// errPlanFileEncrypted is returned when an encrypted plan file is applied without the key.
	errPlanFileEncrypted = errors.New("plan file is encrypted")
	// errPlanFileNotEncrypted is returned when a plain plan file is applied while plan files
	// are encrypted.
	errPlanFileNotEncrypted = errors.New("plan file is not encrypted")
	errDecryptPlanFile      = errors.New("could not decrypt plan file")
)
