// Package domain mirrors ascii/domain/core-types.ascii: the shared vocabulary
// for every Levo component. Behavior lives in the other packages; this package
// is values only and must stay dependency-free.
package domain

// Enum is implemented by every spec enum so tests can check parity with
// ascii/domain/core-types.ascii.
type Enum interface {
	SpecName() string
	Values() []string
}

// RunState mirrors enum RunState.
type RunState string

const (
	RunStateRunning        RunState = "Running"
	RunStateAwaitingReview RunState = "AwaitingReview"
	RunStateBudgetPaused   RunState = "BudgetPaused"
	RunStateNeedsReview    RunState = "NeedsReview"
	RunStateEnded          RunState = "Ended"
	RunStateCancelled      RunState = "Cancelled"
)

func (RunState) SpecName() string { return "RunState" }
func (RunState) Values() []string {
	return []string{"Running", "AwaitingReview", "BudgetPaused", "NeedsReview", "Ended", "Cancelled"}
}

// PauseReason mirrors enum PauseReason.
type PauseReason string

const (
	PauseAwaitingReview PauseReason = "AwaitingReview"
	PauseBudgetHit      PauseReason = "BudgetHit"
	PauseNeedsReview    PauseReason = "NeedsReview"
	PauseBackPressure   PauseReason = "BackPressure"
)

func (PauseReason) SpecName() string { return "PauseReason" }
func (PauseReason) Values() []string {
	return []string{"AwaitingReview", "BudgetHit", "NeedsReview", "BackPressure"}
}

// StepOutcome mirrors enum StepOutcome.
type StepOutcome string

const (
	OutcomeExecuted        StepOutcome = "Executed"
	OutcomeDenied          StepOutcome = "Denied"
	OutcomeSkipped         StepOutcome = "Skipped"
	OutcomeFailed          StepOutcome = "Failed"
	OutcomePausedForReview StepOutcome = "PausedForReview"
	OutcomeHandedOff       StepOutcome = "HandedOff"
)

func (StepOutcome) SpecName() string { return "StepOutcome" }
func (StepOutcome) Values() []string {
	return []string{"Executed", "Denied", "Skipped", "Failed", "PausedForReview", "HandedOff"}
}

// ActionClass mirrors enum ActionClass.
type ActionClass string

const (
	ClassRead         ActionClass = "Read"
	ClassEdit         ActionClass = "Edit"
	ClassSend         ActionClass = "Send"
	ClassSystemChange ActionClass = "SystemChange"
)

func (ActionClass) SpecName() string { return "ActionClass" }
func (ActionClass) Values() []string {
	return []string{"Read", "Edit", "Send", "SystemChange"}
}

// ActionKind mirrors enum ActionKind.
type ActionKind string

const (
	KindClick       ActionKind = "Click"
	KindType        ActionKind = "Type"
	KindScroll      ActionKind = "Scroll"
	KindKeyPress    ActionKind = "KeyPress"
	KindOpenApp     ActionKind = "OpenApp"
	KindFocusWindow ActionKind = "FocusWindow"
	KindReadScreen  ActionKind = "ReadScreen"
	KindRunShortcut ActionKind = "RunShortcut"
)

func (ActionKind) SpecName() string { return "ActionKind" }
func (ActionKind) Values() []string {
	return []string{"Click", "Type", "Scroll", "KeyPress", "OpenApp", "FocusWindow", "ReadScreen", "RunShortcut"}
}

// RiskLevel mirrors enum RiskLevel.
type RiskLevel string

const (
	RiskLow       RiskLevel = "Low"
	RiskSensitive RiskLevel = "Sensitive"
)

func (RiskLevel) SpecName() string { return "RiskLevel" }
func (RiskLevel) Values() []string { return []string{"Low", "Sensitive"} }

// PolicyVerdict mirrors enum PolicyVerdict.
type PolicyVerdict string

const (
	VerdictApprove PolicyVerdict = "Approve"
	VerdictAskUser PolicyVerdict = "AskUser"
	VerdictDeny    PolicyVerdict = "Deny"
)

func (PolicyVerdict) SpecName() string { return "PolicyVerdict" }
func (PolicyVerdict) Values() []string { return []string{"Approve", "AskUser", "Deny"} }

// ApprovalState mirrors enum ApprovalState.
type ApprovalState string

const (
	ApprovalPending     ApprovalState = "Pending"
	ApprovalGranted     ApprovalState = "Granted"
	ApprovalDenied      ApprovalState = "Denied"
	ApprovalExpired     ApprovalState = "Expired"
	ApprovalConsumed    ApprovalState = "Consumed"
	ApprovalInvalidated ApprovalState = "Invalidated"
)

func (ApprovalState) SpecName() string { return "ApprovalState" }
func (ApprovalState) Values() []string {
	return []string{"Pending", "Granted", "Denied", "Expired", "Consumed", "Invalidated"}
}

// AuthMode mirrors enum AuthMode.
type AuthMode string

const (
	AuthLocalSocket         AuthMode = "LocalSocket"
	AuthAPIKey              AuthMode = "ApiKey"
	AuthSubscriptionSession AuthMode = "SubscriptionSession"
)

func (AuthMode) SpecName() string { return "AuthMode" }
func (AuthMode) Values() []string { return []string{"LocalSocket", "ApiKey", "SubscriptionSession"} }

// Capability mirrors enum Capability.
type Capability string

const (
	CapVision         Capability = "Vision"
	CapTextGeneration Capability = "TextGeneration"
	CapToolCalls      Capability = "ToolCalls"
	CapComputerUse    Capability = "ComputerUse"
	CapStreaming      Capability = "Streaming"
)

func (Capability) SpecName() string { return "Capability" }
func (Capability) Values() []string {
	return []string{"Vision", "TextGeneration", "ToolCalls", "ComputerUse", "Streaming"}
}

// PrivacyMode mirrors enum PrivacyMode.
type PrivacyMode string

const (
	PrivacyLocalOnly  PrivacyMode = "LocalOnly"
	PrivacyCloudOptIn PrivacyMode = "CloudOptIn"
)

func (PrivacyMode) SpecName() string { return "PrivacyMode" }
func (PrivacyMode) Values() []string { return []string{"LocalOnly", "CloudOptIn"} }

// ConsentScope mirrors enum ConsentScope.
type ConsentScope string

const (
	ScopeRedactedContext ConsentScope = "RedactedContext"
	ScopeScreenFrames    ConsentScope = "ScreenFrames"
	ScopeFileContents    ConsentScope = "FileContents"
	ScopeTranscription   ConsentScope = "Transcription"
)

func (ConsentScope) SpecName() string { return "ConsentScope" }
func (ConsentScope) Values() []string {
	return []string{"RedactedContext", "ScreenFrames", "FileContents", "Transcription"}
}

// RunCommandKind mirrors enum RunCommandKind.
type RunCommandKind string

const (
	CommandStart  RunCommandKind = "Start"
	CommandSteer  RunCommandKind = "Steer"
	CommandReview RunCommandKind = "Review"
	CommandPause  RunCommandKind = "Pause"
	CommandResume RunCommandKind = "Resume"
	CommandCancel RunCommandKind = "Cancel"
)

func (RunCommandKind) SpecName() string { return "RunCommandKind" }
func (RunCommandKind) Values() []string {
	return []string{"Start", "Steer", "Review", "Pause", "Resume", "Cancel"}
}

// ReviewDecisionKind mirrors enum ReviewDecisionKind.
type ReviewDecisionKind string

const (
	ReviewApprove ReviewDecisionKind = "Approve"
	ReviewDeny    ReviewDecisionKind = "Deny"
	ReviewRenew   ReviewDecisionKind = "Renew"
)

func (ReviewDecisionKind) SpecName() string { return "ReviewDecisionKind" }
func (ReviewDecisionKind) Values() []string { return []string{"Approve", "Deny", "Renew"} }

// MemoryScope mirrors enum MemoryScope.
type MemoryScope string

const (
	MemoryTask MemoryScope = "Task"
	MemoryUser MemoryScope = "User"
)

func (MemoryScope) SpecName() string { return "MemoryScope" }
func (MemoryScope) Values() []string { return []string{"Task", "User"} }

// UtteranceSource mirrors enum UtteranceSource.
type UtteranceSource string

const (
	UtteranceTyped     UtteranceSource = "Typed"
	UtteranceLiveVoice UtteranceSource = "LiveVoice"
)

func (UtteranceSource) SpecName() string { return "UtteranceSource" }
func (UtteranceSource) Values() []string { return []string{"Typed", "LiveVoice"} }

// TaskState mirrors enum TaskState.
type TaskState string

const (
	TaskQueued    TaskState = "Queued"
	TaskActive    TaskState = "Active"
	TaskDone      TaskState = "Done"
	TaskFailed    TaskState = "Failed"
	TaskCancelled TaskState = "Cancelled"
)

func (TaskState) SpecName() string { return "TaskState" }
func (TaskState) Values() []string {
	return []string{"Queued", "Active", "Done", "Failed", "Cancelled"}
}

// InterruptionKind mirrors enum InterruptionKind.
type InterruptionKind string

const (
	InterruptEsc          InterruptionKind = "Esc"
	InterruptStopCommand  InterruptionKind = "StopCommand"
	InterruptTakeover     InterruptionKind = "Takeover"
	InterruptInputHeld    InterruptionKind = "InputHeld"
	InterruptInputRelease InterruptionKind = "InputReleased"
)

func (InterruptionKind) SpecName() string { return "InterruptionKind" }
func (InterruptionKind) Values() []string {
	return []string{"Esc", "StopCommand", "Takeover", "InputHeld", "InputReleased"}
}

// AnnotationKind mirrors enum AnnotationKind.
type AnnotationKind string

const (
	AnnotationHighlight AnnotationKind = "Highlight"
	AnnotationArrow     AnnotationKind = "Arrow"
	AnnotationText      AnnotationKind = "Text"
	AnnotationInk       AnnotationKind = "Ink"
)

func (AnnotationKind) SpecName() string { return "AnnotationKind" }
func (AnnotationKind) Values() []string { return []string{"Highlight", "Arrow", "Text", "Ink"} }

// AnnotationAuthor mirrors enum AnnotationAuthor.
type AnnotationAuthor string

const (
	AuthorAgent AnnotationAuthor = "Agent"
	AuthorUser  AnnotationAuthor = "User"
)

func (AnnotationAuthor) SpecName() string { return "AnnotationAuthor" }
func (AnnotationAuthor) Values() []string { return []string{"Agent", "User"} }

// AuthorizationBasis mirrors enum AuthorizationBasis.
type AuthorizationBasis string

const (
	BasisPreauthorized    AuthorizationBasis = "Preauthorized"
	BasisExactRequested   AuthorizationBasis = "ExactRequested"
	BasisActionTimeReview AuthorizationBasis = "ActionTimeReview"
	BasisDefaultAllowed   AuthorizationBasis = "DefaultAllowed"
	BasisBlocked          AuthorizationBasis = "Blocked"
)

func (AuthorizationBasis) SpecName() string { return "AuthorizationBasis" }
func (AuthorizationBasis) Values() []string {
	return []string{"Preauthorized", "ExactRequested", "ActionTimeReview", "DefaultAllowed", "Blocked"}
}

// RunEventType mirrors enum RunEventType.
type RunEventType string

const (
	EventTaskStarted             RunEventType = "TaskStarted"
	EventStepStarted             RunEventType = "StepStarted"
	EventActionProposed          RunEventType = "ActionProposed"
	EventApprovalRequested       RunEventType = "ApprovalRequested"
	EventApprovalGranted         RunEventType = "ApprovalGranted"
	EventApprovalDenied          RunEventType = "ApprovalDenied"
	EventApprovalExpired         RunEventType = "ApprovalExpired"
	EventTokenConsumed           RunEventType = "TokenConsumed"
	EventActionExecuted          RunEventType = "ActionExecuted"
	EventActionFailed            RunEventType = "ActionFailed"
	EventProviderFailed          RunEventType = "ProviderFailed"
	EventConsentRequested        RunEventType = "ConsentRequested"
	EventConsentGranted          RunEventType = "ConsentGranted"
	EventConsentRevoked          RunEventType = "ConsentRevoked"
	EventPreauthorizationGranted RunEventType = "PreauthorizationGranted"
	EventHandoffStarted          RunEventType = "HandoffStarted"
	EventBudgetHit               RunEventType = "BudgetHit"
	EventPaused                  RunEventType = "Paused"
	EventResumed                 RunEventType = "Resumed"
	EventSubscriberDetached      RunEventType = "SubscriberDetached"
	EventRunEnded                RunEventType = "RunEnded"
)

func (RunEventType) SpecName() string { return "RunEventType" }
func (RunEventType) Values() []string {
	return []string{
		"TaskStarted", "StepStarted", "ActionProposed", "ApprovalRequested", "ApprovalGranted",
		"ApprovalDenied", "ApprovalExpired", "TokenConsumed", "ActionExecuted", "ActionFailed",
		"ProviderFailed", "ConsentRequested", "ConsentGranted", "ConsentRevoked",
		"PreauthorizationGranted", "HandoffStarted", "BudgetHit", "Paused", "Resumed",
		"SubscriberDetached", "RunEnded",
	}
}

// AllEnums returns one zero value per spec enum, in declaration order of
// ascii/domain/core-types.ascii.
func AllEnums() []Enum {
	return []Enum{
		RunState(""), PauseReason(""), StepOutcome(""), ActionClass(""), ActionKind(""),
		RiskLevel(""), PolicyVerdict(""), ApprovalState(""), AuthMode(""), Capability(""),
		PrivacyMode(""), ConsentScope(""), RunCommandKind(""), ReviewDecisionKind(""),
		MemoryScope(""), UtteranceSource(""), TaskState(""), InterruptionKind(""),
		AnnotationKind(""), AnnotationAuthor(""), AuthorizationBasis(""), RunEventType(""),
	}
}

// DeclaredTypes lists every non-enum type declared in
// ascii/domain/core-types.ascii, for the parity test.
var DeclaredTypes = []string{
	"TaskId", "RunId", "StepId", "ProviderId", "ModelId", "ActionTarget", "Action",
	"Observation", "TokenHandle", "ApprovalToken", "RunBudget", "BudgetAdjustment",
	"PrivacyZone", "Consent", "ModelRequest", "Usage", "ModelResponse", "ProviderRecord",
	"CredentialHandle", "RunCommand", "ReviewDecision", "ContextPack", "EgressExtract",
	"StepResult", "RunEvent", "RetentionPolicy", "Checkpoint", "PolicyRule", "PolicyRules",
	"PolicyDecision", "Preauthorization", "SendRequest", "TaskIntent", "DisplayInfo",
	"Annotation", "ProbeResult", "MemoryEntry",
}
