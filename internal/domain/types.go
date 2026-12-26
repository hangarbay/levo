package domain

// Records mirror the non-enum types of ascii/domain/core-types.ascii.
// Optional fields (?T) are pointers; arrays are slices; Map<Text, Text> is a
// string-keyed map. Timestamps are Unix epoch seconds, UTC.

type (
	TaskId     string
	RunId      string
	StepId     string
	ProviderId string
	ModelId    string
)

// TokenHandle is an opaque, cryptographically random, single-use handle to
// approval state held by core.policy-and-approval. It carries no semantics.
type TokenHandle string

type ActionTarget struct {
	App         string  `json:"app"`
	WindowTitle *string `json:"window_title,omitempty"`
	ElementID   *string `json:"element_id,omitempty"`
	DisplayID   *string `json:"display_id,omitempty"`
}

type Action struct {
	ActionID        StepId            `json:"action_id"`
	Kind            ActionKind        `json:"kind"`
	Class           ActionClass       `json:"action_class"`
	Target          ActionTarget      `json:"target"`
	Arguments       map[string]string `json:"arguments"`
	ProposedContent *string           `json:"proposed_content,omitempty"`
	Risk            RiskLevel         `json:"risk"`
}

type Observation struct {
	CapturedAt   int64  `json:"captured_at"`
	ScreenDigest string `json:"screen_digest"`
	AXDigest     string `json:"ax_digest"`
}

type ApprovalToken struct {
	TokenID             TokenHandle   `json:"token_id"`
	RunID               RunId         `json:"run_id"`
	StepID              StepId        `json:"step_id"`
	ActionDigest        string        `json:"action_digest"`
	Target              ActionTarget  `json:"target"`
	ObservedStateDigest string        `json:"observed_state_digest"`
	ExpiresAt           int64         `json:"expires_at"`
	State               ApprovalState `json:"state"`
}

type RunBudget struct {
	MaxSteps         int   `json:"max_steps"`
	WallClockSeconds int64 `json:"wall_clock_seconds"`
	CostMilli        int64 `json:"cost_milli"`
	MaxRetries       int   `json:"max_retries"`
}

type BudgetAdjustment struct {
	Steps            *int   `json:"steps,omitempty"`
	WallClockSeconds *int64 `json:"wall_clock_seconds,omitempty"`
	CostMilli        *int64 `json:"cost_milli,omitempty"`
	MaxRetries       *int   `json:"max_retries,omitempty"`
}

type PrivacyZone struct {
	Mode             PrivacyMode  `json:"mode"`
	AllowedProviders []ProviderId `json:"allowed_providers"`
}

type Consent struct {
	TaskID     TaskId         `json:"task_id"`
	ProviderID ProviderId     `json:"provider_id"`
	Scopes     []ConsentScope `json:"scopes"`
	GrantedAt  int64          `json:"granted_at"`
}

type ModelRequest struct {
	RunID                RunId        `json:"run_id"`
	StepID               StepId       `json:"step_id"`
	ContextDigest        string       `json:"context_digest"`
	RequiredCapabilities []Capability `json:"required_capabilities"`
	PrivacyZone          PrivacyZone  `json:"privacy_zone"`
}

type Usage struct {
	TokensIn  int64 `json:"tokens_in"`
	TokensOut int64 `json:"tokens_out"`
	CostMilli int64 `json:"cost_milli"`
}

type ModelResponse struct {
	ProposedActions []Action `json:"proposed_actions"`
	Thought         *string  `json:"thought,omitempty"`
	Usage           Usage    `json:"usage"`
}

type ProviderRecord struct {
	ProviderID   ProviderId   `json:"provider_id"`
	ModelID      ModelId      `json:"model_id"`
	Capabilities []Capability `json:"capabilities"`
	AuthMode     AuthMode     `json:"auth_mode"`
	ContextLimit int          `json:"context_limit"`
	LatencyClass string       `json:"latency_class"`
}

type CredentialHandle struct {
	ProviderID ProviderId `json:"provider_id"`
	AuthMode   AuthMode   `json:"auth_mode"`
	HandleID   string     `json:"handle_id"`
}

type RunCommand struct {
	Kind        RunCommandKind    `json:"kind"`
	TaskID      *TaskId           `json:"task_id,omitempty"`
	RunID       *RunId            `json:"run_id,omitempty"`
	Goal        *string           `json:"goal,omitempty"`
	PrivacyZone *PrivacyZone      `json:"privacy_zone,omitempty"`
	Budget      *RunBudget        `json:"budget,omitempty"`
	Adjustment  *BudgetAdjustment `json:"adjustment,omitempty"`
	Note        *string           `json:"note,omitempty"`
	Review      *ReviewDecision   `json:"review,omitempty"`
	// ScreenFrames records the user's explicit choice to send the current
	// screen image to the model. It is honored only when the provider declares
	// Vision; cloud runs additionally require ScreenFrames consent.
	ScreenFrames *bool `json:"screen_frames,omitempty"`
}

type ReviewDecision struct {
	TokenID TokenHandle        `json:"token_id"`
	Kind    ReviewDecisionKind `json:"kind"`
}

type EgressImage struct {
	// Data is omitted from JSON so a context pack or log cannot accidentally
	// serialize raw screen pixels.
	Data []byte `json:"-"`
	MIME string `json:"mime,omitempty"`
}

type EgressExtract struct {
	Text       string       `json:"text"`
	Redactions []string     `json:"redactions"`
	Image      *EgressImage `json:"image,omitempty"`
}

type ContextPack struct {
	RunID         RunId          `json:"run_id"`
	Goal          string         `json:"goal"`
	Observations  []Observation  `json:"observations"`
	MemoryRefs    []string       `json:"memory_refs"`
	EgressNote    string         `json:"egress_note"`
	Redactions    []string       `json:"redactions"`
	EgressExtract *EgressExtract `json:"egress_extract,omitempty"`
}

type StepResult struct {
	StepID   StepId        `json:"step_id"`
	Outcomes []StepOutcome `json:"outcomes"`
}

type RunEvent struct {
	Type    RunEventType      `json:"type"`
	At      int64             `json:"at"`
	Payload map[string]string `json:"payload"`
}

type RetentionPolicy struct {
	StoreScreenshots bool  `json:"store_screenshots"`
	TTLSeconds       int64 `json:"ttl_seconds"`
	DeleteAtTaskEnd  bool  `json:"delete_at_task_end"`
}

type Checkpoint struct {
	RunID       RunId        `json:"run_id"`
	StepID      StepId       `json:"step_id"`
	Observation *Observation `json:"observation,omitempty"`
	Action      *Action      `json:"action,omitempty"`
	TokenID     *TokenHandle `json:"token_id,omitempty"`
	Outcome     *StepOutcome `json:"outcome,omitempty"`
}

type PolicyRule struct {
	App     string        `json:"app"`
	Verdict PolicyVerdict `json:"verdict"`
}

type PolicyRules struct {
	Rules        []PolicyRule `json:"rules"`
	FloorsLocked bool         `json:"floors_locked"`
}

type PolicyDecision struct {
	Verdict PolicyVerdict      `json:"verdict"`
	Basis   AuthorizationBasis `json:"basis"`
	Reason  string             `json:"reason"`
}

type Preauthorization struct {
	TaskID    TaskId       `json:"task_id"`
	Kinds     []ActionKind `json:"kinds"`
	Apps      []string     `json:"apps"`
	GrantedAt int64        `json:"granted_at"`
	ExpiresAt *int64       `json:"expires_at,omitempty"`
}

type SendRequest struct {
	Recipients    []string `json:"recipients"`
	Subject       *string  `json:"subject,omitempty"`
	ContentDigest string   `json:"content_digest"`
	Attachments   []string `json:"attachments"`
}

type TaskIntent struct {
	Goal             string        `json:"goal"`
	Sends            []SendRequest `json:"sends"`
	RequestedChanges []string      `json:"requested_changes"`
}

type DisplayInfo struct {
	DisplayID string `json:"display_id"`
	IsActive  bool   `json:"is_active"`
	Bounds    string `json:"bounds"`
}

type Annotation struct {
	AnnotationID string           `json:"annotation_id"`
	Kind         AnnotationKind   `json:"kind"`
	Target       *ActionTarget    `json:"target,omitempty"`
	Region       *string          `json:"region,omitempty"`
	Stroke       []byte           `json:"stroke,omitempty"`
	CreatedBy    AnnotationAuthor `json:"created_by"`
	CreatedAt    int64            `json:"created_at"`
}

type ProbeResult struct {
	ProviderID   ProviderId   `json:"provider_id"`
	Reachable    bool         `json:"reachable"`
	AuthValid    bool         `json:"auth_valid"`
	Capabilities []Capability `json:"capabilities"`
	ProbedAt     int64        `json:"probed_at"`
	Synthetic    bool         `json:"synthetic"`
}

type MemoryEntry struct {
	Key       string      `json:"key"`
	Scope     MemoryScope `json:"scope"`
	TaskID    *TaskId     `json:"task_id,omitempty"`
	Value     string      `json:"value"`
	UpdatedAt int64       `json:"updated_at"`
}
