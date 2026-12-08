package cappbackend

// WhoAmIResponse is GET /api/v1/auth/whoami (capp-backend PR #250). Switch to
// github.com/dana-team/capp-backend/pkg/api/auth once it is on main.
type WhoAmIResponse struct {
	Username     string   `json:"username"`
	Groups       []string `json:"groups"`
	AuthProvider string   `json:"authProvider,omitempty"`
}

// ImageBuild DTOs: the contract of plan 1 Tasks 2-3 (another team member is
// implementing them in capp-backend). Switch to
// github.com/dana-team/capp-backend/pkg/api/imagebuilds once it lands.

// ImageBuildRequest is the body of POST .../imagebuilds.
type ImageBuildRequest struct {
	Name          string `json:"name"`
	GitURL        string `json:"gitUrl"`
	Revision      string `json:"revision,omitempty"`
	ContextDir    string `json:"contextDir,omitempty"`
	CloneSecret   string `json:"cloneSecret,omitempty"`
	BuildFileMode string `json:"buildFileMode,omitempty"`
	OutputImage   string `json:"outputImage"`
	PushSecret    string `json:"pushSecret,omitempty"`
}

// ImageBuildUpdateRequest is the body of PUT .../imagebuilds/:name, a full spec replacement.
type ImageBuildUpdateRequest struct {
	GitURL        string `json:"gitUrl"`
	Revision      string `json:"revision,omitempty"`
	ContextDir    string `json:"contextDir,omitempty"`
	CloneSecret   string `json:"cloneSecret,omitempty"`
	BuildFileMode string `json:"buildFileMode,omitempty"`
	OutputImage   string `json:"outputImage"`
	PushSecret    string `json:"pushSecret,omitempty"`
}

// ImageBuildCondition is one status condition.
type ImageBuildCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ImageBuildResponse is an ImageBuild with its derived phase.
type ImageBuildResponse struct {
	Name               string                `json:"name"`
	Namespace          string                `json:"namespace"`
	GitURL             string                `json:"gitUrl"`
	Revision           string                `json:"revision,omitempty"`
	CloneSecret        string                `json:"cloneSecret,omitempty"`
	BuildFileMode      string                `json:"buildFileMode,omitempty"`
	OutputImage        string                `json:"outputImage"`
	PushSecret         string                `json:"pushSecret,omitempty"`
	Phase              string                `json:"phase"`
	Message            string                `json:"message,omitempty"`
	LatestImage        string                `json:"latestImage,omitempty"`
	LastBuildRun       string                `json:"lastBuildRun,omitempty"`
	Generation         int64                 `json:"generation"`
	ObservedGeneration int64                 `json:"observedGeneration"`
	Conditions         []ImageBuildCondition `json:"conditions,omitempty"`
}
