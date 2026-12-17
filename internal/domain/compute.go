package domain

type ComputeRequest struct {
	OnDelta        func(string) `json:"-"`
	ExplicitPolish bool         `json:"-"`
	Text           string       `json:"text"`
	Scene          string       `json:"scene"`
	AppName        string       `json:"appName"`
	DeviceName     string       `json:"deviceName"`
	SkipPolish     bool         `json:"skipPolish"`
	Audio          *AudioBuffer `json:"-"`
}

type ComputeResult struct {
	RawText      string `json:"rawText"`
	PolishedText string `json:"polishedText"`
	FinalText    string `json:"finalText"`
	Scene        string `json:"scene"`
	STTModel     string `json:"sttModel,omitempty"`
	AIModel      string `json:"aiModel"`
}
