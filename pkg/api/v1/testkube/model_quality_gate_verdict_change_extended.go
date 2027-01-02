package testkube

import "maps"

// QualityGateSelectorLabel is the label a webhook selector names a Quality Gate by. It is
// reserved: a subject key or tag of the same name cannot override the gate's name.
const QualityGateSelectorLabel = "qualitygate"

// qualityGateVerdictEventTypes maps each verdict to the event that reports a change to it.
var qualityGateVerdictEventTypes = map[string]EventType{
	"passed":  BECOME_QUALITYGATE_PASSED_EventType,
	"blocked": BECOME_QUALITYGATE_BLOCKED_EventType,
	"pending": BECOME_QUALITYGATE_PENDING_EventType,
	"held":    BECOME_QUALITYGATE_HELD_EventType,
}

// QualityGateVerdictEventType returns the event for a change to the verdict, and false for a
// verdict it does not know.
func QualityGateVerdictEventType(verdict string) (EventType, bool) {
	t, ok := qualityGateVerdictEventTypes[verdict]
	return t, ok
}

// IsQualityGateVerdict reports whether the event type reports a Quality Gate verdict change.
func (t EventType) IsQualityGateVerdict() bool {
	for _, v := range qualityGateVerdictEventTypes {
		if v == t {
			return true
		}
	}
	return false
}

// Labels are what a webhook selector matches for a verdict change: the gate's where tags, then
// the evaluation's subject values, which are more specific and win on the same key, then the
// gate's name under QualityGateSelectorLabel.
func (c *QualityGateVerdictChange) Labels() map[string]string {
	if c == nil {
		return nil
	}
	result := make(map[string]string, len(c.Tags)+len(c.Subject)+1)
	maps.Copy(result, c.Tags)
	maps.Copy(result, c.Subject)
	result[QualityGateSelectorLabel] = c.GateName
	return result
}
