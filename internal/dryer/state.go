package dryer

import (
	"fmt"
	"sync"
)

// Thresholds control finished-cycle detection (watts / consecutive readings).
type Thresholds struct {
	RunningThreshold int
	HeatingThreshold int
	OffThreshold     int
	CoolingThreshold int
	CooldownReadings int
	// RearmReadings is how many consecutive readings at or above CoolingThreshold
	// are required, after a notification, to clear NotificationSent and treat
	// the cycle as still running. 0 disables this path (heating still re-arms).
	RearmReadings int
}

// State is the in-memory dryer monitoring state machine.
type State struct {
	mu sync.Mutex

	PreviousPower            float64 `json:"previousPower"`
	ConsecutiveLowReadings   int     `json:"consecutiveLowReadings"`
	ConsecutiveRearmReadings int     `json:"consecutiveRearmReadings"`
	NotificationSent         bool    `json:"notificationSent"`
	HasSeenHeatingThisCycle  bool    `json:"hasSeenHeatingThisCycle"`
	IsFirstCheck             bool    `json:"isFirstCheck"`
}

// NewState returns a fresh monitoring state (first check pending).
func NewState() *State {
	return &State{IsFirstCheck: true}
}

// Snapshot is a copy of state fields for JSON / inspection.
type Snapshot struct {
	PreviousPower            float64 `json:"previousPower"`
	ConsecutiveLowReadings   int     `json:"consecutiveLowReadings"`
	ConsecutiveRearmReadings int     `json:"consecutiveRearmReadings"`
	NotificationSent         bool    `json:"notificationSent"`
	HasSeenHeatingThisCycle  bool    `json:"hasSeenHeatingThisCycle"`
	IsFirstCheck             bool    `json:"isFirstCheck"`
}

// Snapshot returns a copy of the current state.
func (s *State) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{
		PreviousPower:            s.PreviousPower,
		ConsecutiveLowReadings:   s.ConsecutiveLowReadings,
		ConsecutiveRearmReadings: s.ConsecutiveRearmReadings,
		NotificationSent:         s.NotificationSent,
		HasSeenHeatingThisCycle:  s.HasSeenHeatingThisCycle,
		IsFirstCheck:             s.IsFirstCheck,
	}
}

// Reset clears monitoring state to the initial values.
func (s *State) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PreviousPower = 0
	s.ConsecutiveLowReadings = 0
	s.ConsecutiveRearmReadings = 0
	s.NotificationSent = false
	s.HasSeenHeatingThisCycle = false
	s.IsFirstCheck = true
}

// Phase describes which branch of the state machine ran for a reading.
type Phase string

const (
	PhaseFirstCheck Phase = "first_check"
	PhaseHeating    Phase = "heating"
	PhaseFinishing  Phase = "finishing"
	PhaseCooling    Phase = "cooling_or_running"
	PhaseIdle       Phase = "idle"
)

// Evaluation is the result of applying one power reading to the state machine.
type Evaluation struct {
	CurrentPower             float64
	PreviousPower            float64
	WasRunning               bool
	IsRunning                bool
	IsHeating                bool
	IsOff                    bool
	IsCooling                bool
	IsFinishedReading        bool
	HasSeenHeatingThisCycle  bool
	ConsecutiveLowReadings   int
	ConsecutiveRearmReadings int
	NotificationSent         bool
	ShouldNotify             bool
	Phase                    Phase
	LogLines                 []string
}

// ApplyReading updates state from a power reading (watts) and returns what happened.
// It does not send notifications; the caller should call MarkNotificationSent on success.
func (s *State) ApplyReading(currentPower float64, t Thresholds) Evaluation {
	s.mu.Lock()
	defer s.mu.Unlock()

	previousPower := s.PreviousPower
	wasRunning := previousPower > float64(t.RunningThreshold)
	isRunning := currentPower > float64(t.RunningThreshold)
	isHeating := currentPower > float64(t.HeatingThreshold)
	isOff := currentPower < float64(t.OffThreshold)
	isCooling := s.HasSeenHeatingThisCycle && !isHeating && currentPower >= float64(t.CoolingThreshold)
	isFinishedReading := s.HasSeenHeatingThisCycle && !isHeating && currentPower < float64(t.CoolingThreshold)

	ev := Evaluation{
		CurrentPower:      currentPower,
		PreviousPower:     previousPower,
		WasRunning:        wasRunning,
		IsRunning:         isRunning,
		IsHeating:         isHeating,
		IsOff:             isOff,
		IsCooling:         isCooling,
		IsFinishedReading: isFinishedReading,
	}

	switch {
	case s.IsFirstCheck:
		ev.Phase = PhaseFirstCheck
		ev.LogLines = append(ev.LogLines, "📍 First check - initializing state")
		s.IsFirstCheck = false
		if isHeating {
			s.HasSeenHeatingThisCycle = true
			ev.LogLines = append(ev.LogLines, formatPower("🔥 Dryer heating", currentPower))
		} else if isRunning {
			ev.LogLines = append(ev.LogLines, formatPower("🌀 Dryer running/cooling", currentPower))
		} else {
			ev.LogLines = append(ev.LogLines, formatPower("😴 Idle", currentPower))
		}

	case isHeating:
		ev.Phase = PhaseHeating
		if s.NotificationSent {
			ev.LogLines = append(ev.LogLines, "🔄 New cycle detected - resetting notification flag")
		}
		s.HasSeenHeatingThisCycle = true
		s.ConsecutiveLowReadings = 0
		s.ConsecutiveRearmReadings = 0
		s.NotificationSent = false
		ev.LogLines = append(ev.LogLines, formatPower("🔥 Dryer heating", currentPower))

	case isFinishedReading:
		ev.Phase = PhaseFinishing
		s.ConsecutiveRearmReadings = 0
		s.ConsecutiveLowReadings++
		ev.LogLines = append(ev.LogLines,
			formatFinishing(s.ConsecutiveLowReadings, t.CooldownReadings, t.CoolingThreshold))
		if s.ConsecutiveLowReadings >= t.CooldownReadings && !s.NotificationSent {
			ev.ShouldNotify = true
			ev.LogLines = append(ev.LogLines, "🎉 Dryer finished! Sending notification...")
		}

	case isCooling || isRunning:
		ev.Phase = PhaseCooling
		s.ConsecutiveLowReadings = 0
		ev.LogLines = append(ev.LogLines, formatPower("🌀 Dryer running/cooling", currentPower))
		if s.NotificationSent && t.RearmReadings > 0 && currentPower >= float64(t.CoolingThreshold) {
			s.ConsecutiveRearmReadings++
			ev.LogLines = append(ev.LogLines,
				formatRearm(s.ConsecutiveRearmReadings, t.RearmReadings, t.CoolingThreshold))
			if s.ConsecutiveRearmReadings >= t.RearmReadings {
				s.NotificationSent = false
				s.ConsecutiveRearmReadings = 0
				ev.LogLines = append(ev.LogLines, "🔄 Cycle still running after notification - re-arming")
			}
		} else {
			s.ConsecutiveRearmReadings = 0
		}

	default:
		ev.Phase = PhaseIdle
		s.ConsecutiveRearmReadings = 0
		ev.LogLines = append(ev.LogLines, formatPower("😴 Idle", currentPower))
	}

	s.PreviousPower = currentPower

	ev.HasSeenHeatingThisCycle = s.HasSeenHeatingThisCycle
	ev.ConsecutiveLowReadings = s.ConsecutiveLowReadings
	ev.ConsecutiveRearmReadings = s.ConsecutiveRearmReadings
	ev.NotificationSent = s.NotificationSent
	return ev
}

// MarkNotificationSent sets the notification flag after a successful send.
func (s *State) MarkNotificationSent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.NotificationSent = true
	s.ConsecutiveRearmReadings = 0
}

func formatPower(prefix string, w float64) string {
	return fmt.Sprintf("%s (%.1fW)", prefix, w)
}

func formatFinishing(n, need, threshold int) string {
	return fmt.Sprintf("📉 Finishing: %d/%d consecutive readings below %dW", n, need, threshold)
}

func formatRearm(n, need, threshold int) string {
	return fmt.Sprintf("📈 Rearm: %d/%d consecutive readings at or above %dW", n, need, threshold)
}
