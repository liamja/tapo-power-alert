package dryer

import "testing"

func defaults() Thresholds {
	return Thresholds{
		RunningThreshold: 800,
		HeatingThreshold: 1500,
		OffThreshold:     50,
		CoolingThreshold: 100,
		CooldownReadings: 3,
		RearmReadings:    3,
	}
}

func TestFirstCheckInitializesWithoutNotify(t *testing.T) {
	s := NewState()
	ev := s.ApplyReading(10, defaults())
	if ev.Phase != PhaseFirstCheck {
		t.Fatalf("phase=%s want first_check", ev.Phase)
	}
	if ev.ShouldNotify {
		t.Fatal("should not notify on first check")
	}
	snap := s.Snapshot()
	if snap.IsFirstCheck {
		t.Fatal("isFirstCheck should be false after first reading")
	}
	if snap.PreviousPower != 10 {
		t.Fatalf("previousPower=%v", snap.PreviousPower)
	}
}

func TestHeatingThenCooldownNotifiesOnce(t *testing.T) {
	s := NewState()
	th := defaults()

	// First check while idle
	s.ApplyReading(5, th)

	// Heating starts a cycle
	ev := s.ApplyReading(2000, th)
	if ev.Phase != PhaseHeating || !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatalf("expected heating cycle start: %+v", ev)
	}
	if s.Snapshot().NotificationSent {
		t.Fatal("notificationSent should be false during heating")
	}

	// Cooling tumble — still above cooling threshold
	ev = s.ApplyReading(250, th)
	if ev.Phase != PhaseCooling {
		t.Fatalf("phase=%s want cooling_or_running", ev.Phase)
	}
	if ev.ShouldNotify {
		t.Fatal("should not notify while cooling")
	}

	// Finished readings
	for i := 1; i <= 2; i++ {
		ev = s.ApplyReading(20, th)
		if ev.Phase != PhaseFinishing {
			t.Fatalf("reading %d: phase=%s", i, ev.Phase)
		}
		if ev.ShouldNotify {
			t.Fatalf("should not notify before cooldown readings complete (i=%d)", i)
		}
		if ev.ConsecutiveLowReadings != i {
			t.Fatalf("consecutive=%d want %d", ev.ConsecutiveLowReadings, i)
		}
	}

	ev = s.ApplyReading(15, th)
	if !ev.ShouldNotify {
		t.Fatal("expected ShouldNotify on 3rd finished reading")
	}

	s.MarkNotificationSent()
	if !s.Snapshot().NotificationSent {
		t.Fatal("notificationSent not set")
	}

	// Further low readings must not re-notify
	ev = s.ApplyReading(10, th)
	if ev.ShouldNotify {
		t.Fatal("must not notify again until next heating cycle")
	}

	// New heating cycle resets the flag
	ev = s.ApplyReading(1800, th)
	if ev.Phase != PhaseHeating {
		t.Fatalf("phase=%s", ev.Phase)
	}
	if s.Snapshot().NotificationSent {
		t.Fatal("notificationSent should reset on new heating cycle")
	}
	if s.Snapshot().ConsecutiveLowReadings != 0 {
		t.Fatal("consecutive low readings should reset on heating")
	}
}

func TestFinishedRequiresHeatingFirst(t *testing.T) {
	s := NewState()
	th := defaults()
	s.ApplyReading(5, th) // first check idle

	// Low power without ever heating should be idle, not finishing
	ev := s.ApplyReading(10, th)
	if ev.Phase != PhaseIdle {
		t.Fatalf("phase=%s want idle", ev.Phase)
	}
	if ev.IsFinishedReading {
		t.Fatal("isFinishedReading should be false without heating")
	}
	if ev.ShouldNotify {
		t.Fatal("must not notify without heating")
	}
}

func TestCoolingResetsConsecutiveLow(t *testing.T) {
	s := NewState()
	th := defaults()
	s.ApplyReading(5, th)
	s.ApplyReading(2000, th)
	s.ApplyReading(20, th)        // finishing 1/3
	s.ApplyReading(20, th)        // finishing 2/3
	ev := s.ApplyReading(200, th) // back to cooling
	if ev.Phase != PhaseCooling {
		t.Fatalf("phase=%s", ev.Phase)
	}
	if s.Snapshot().ConsecutiveLowReadings != 0 {
		t.Fatalf("consecutive=%d want 0 after cooling", s.Snapshot().ConsecutiveLowReadings)
	}
}

func TestReset(t *testing.T) {
	s := NewState()
	th := defaults()
	s.ApplyReading(2000, th)
	s.MarkNotificationSent()
	s.Reset()
	snap := s.Snapshot()
	if !snap.IsFirstCheck || snap.NotificationSent || snap.HasSeenHeatingThisCycle || snap.PreviousPower != 0 || snap.ConsecutiveRearmReadings != 0 || snap.ConsecutiveLowReadings != 0 {
		t.Fatalf("reset incomplete: %+v", snap)
	}
}

func TestFirstCheckDuringHeatingMarksCycle(t *testing.T) {
	s := NewState()
	ev := s.ApplyReading(2200, defaults())
	if ev.Phase != PhaseFirstCheck {
		t.Fatalf("phase=%s", ev.Phase)
	}
	if !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatal("expected hasSeenHeatingThisCycle after first-check heating")
	}
}

// s8Thresholds are the live Galaxy S8 settings from 1 Dec 2026.
func s8Thresholds() Thresholds {
	return Thresholds{
		RunningThreshold: 50,
		HeatingThreshold: 400,
		OffThreshold:     5,
		CoolingThreshold: 100,
		CooldownReadings: 3,
		RearmReadings:    3,
	}
}

// TestDec1CycleRearmsAfterSustainedRunning replays the 1 Dec 2026 dryer cycle:
// a 16:14 pause notified at 16:16, a one-minute 107W anti-crease tumble at 16:28
// must not re-arm, a six-minute 316–377W phase at 17:05–17:10 must re-arm, and
// the real end at 17:11 must notify at 17:13.
func TestDec1CycleRearmsAfterSustainedRunning(t *testing.T) {
	s := NewState()
	th := s8Thresholds()

	// First check while idle (12:51 / pre-cycle).
	ev := s.ApplyReading(6.2, th)
	if ev.Phase != PhaseFirstCheck || ev.ShouldNotify {
		t.Fatalf("first check: phase=%s notify=%v", ev.Phase, ev.ShouldNotify)
	}

	// Cycle start and heating (condensed: last heating reading at 16:13 was 459.6W).
	if ev := s.ApplyReading(132.9, th); ev.Phase != PhaseCooling {
		t.Fatalf("start running: phase=%s", ev.Phase)
	}
	if ev := s.ApplyReading(459.6, th); ev.Phase != PhaseHeating || !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatalf("heating: phase=%s seen=%v", ev.Phase, s.Snapshot().HasSeenHeatingThisCycle)
	}

	// 16:14–16:16: power drops to ~6W; notify on the 3rd finished reading.
	if ev := s.ApplyReading(6.4, th); ev.Phase != PhaseFinishing || ev.ShouldNotify || ev.ConsecutiveLowReadings != 1 {
		t.Fatalf("16:14: ev=%+v", ev)
	}
	if ev := s.ApplyReading(6.3, th); ev.Phase != PhaseFinishing || ev.ShouldNotify || ev.ConsecutiveLowReadings != 2 {
		t.Fatalf("16:15: ev=%+v", ev)
	}
	ev = s.ApplyReading(6.3, th)
	if ev.Phase != PhaseFinishing || !ev.ShouldNotify || ev.ConsecutiveLowReadings != 3 {
		t.Fatalf("16:16 should notify: phase=%s notify=%v consec=%d", ev.Phase, ev.ShouldNotify, ev.ConsecutiveLowReadings)
	}
	s.MarkNotificationSent()
	if !s.Snapshot().NotificationSent || !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatalf("after 16:16 send: %+v", s.Snapshot())
	}

	// Further standby at ~6W must not notify again.
	for _, pwr := range []float64{6.3, 6.2, 6.0, 6.0, 5.9, 6.3} {
		ev = s.ApplyReading(pwr, th)
		if ev.ShouldNotify {
			t.Fatalf("post-notify standby at %.1fW should not notify", pwr)
		}
		if ev.Phase != PhaseFinishing {
			t.Fatalf("standby at %.1fW: phase=%s", pwr, ev.Phase)
		}
	}

	// 16:28: single 107.5W anti-crease tumble — 1/3 rearm, flag stays set.
	ev = s.ApplyReading(107.5, th)
	if ev.Phase != PhaseCooling {
		t.Fatalf("16:28 phase=%s want cooling_or_running", ev.Phase)
	}
	if ev.ShouldNotify {
		t.Fatal("16:28 must not notify")
	}
	if !s.Snapshot().NotificationSent {
		t.Fatal("16:28 one-minute tumble must not clear notificationSent")
	}
	if ev.ConsecutiveRearmReadings != 1 || s.Snapshot().ConsecutiveRearmReadings != 1 {
		t.Fatalf("16:28 rearm count=%d want 1", ev.ConsecutiveRearmReadings)
	}
	if !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatal("hasSeenHeatingThisCycle must stay true through a tumble")
	}

	// 16:29 back to ~6W: rearm counter resets; finishing 3/3 must not re-notify.
	ev = s.ApplyReading(6.0, th)
	if ev.Phase != PhaseFinishing || ev.ConsecutiveRearmReadings != 0 {
		t.Fatalf("16:29: phase=%s rearm=%d", ev.Phase, ev.ConsecutiveRearmReadings)
	}
	if ev.ShouldNotify || !s.Snapshot().NotificationSent {
		t.Fatal("16:29 must not re-notify or clear the flag")
	}
	s.ApplyReading(6.0, th)
	ev = s.ApplyReading(5.8, th) // 3/3 again
	if ev.ShouldNotify || ev.ConsecutiveLowReadings != 3 {
		t.Fatalf("16:31 second 3/3: notify=%v consec=%d", ev.ShouldNotify, ev.ConsecutiveLowReadings)
	}

	// 16:50 93.6W is below cooling threshold, so it stays finishing (not a rearm tick).
	ev = s.ApplyReading(93.6, th)
	if ev.Phase != PhaseFinishing || ev.ShouldNotify || ev.ConsecutiveRearmReadings != 0 {
		t.Fatalf("16:50 93.6W should stay finishing: %+v", ev)
	}

	// 17:04 68.1W, still below 100W.
	ev = s.ApplyReading(68.1, th)
	if ev.Phase != PhaseFinishing || ev.ShouldNotify {
		t.Fatalf("17:04: %+v", ev)
	}

	// 17:05–17:07: three consecutive readings above 100W re-arm; heating flag stays set.
	ev = s.ApplyReading(316.3, th)
	if ev.Phase != PhaseCooling || ev.ConsecutiveRearmReadings != 1 || !s.Snapshot().NotificationSent {
		t.Fatalf("17:05: phase=%s rearm=%d sent=%v", ev.Phase, ev.ConsecutiveRearmReadings, s.Snapshot().NotificationSent)
	}
	ev = s.ApplyReading(377.5, th)
	if ev.ConsecutiveRearmReadings != 2 || !s.Snapshot().NotificationSent {
		t.Fatalf("17:06: rearm=%d sent=%v", ev.ConsecutiveRearmReadings, s.Snapshot().NotificationSent)
	}
	ev = s.ApplyReading(377.6, th)
	if ev.Phase != PhaseCooling {
		t.Fatalf("17:07 phase=%s", ev.Phase)
	}
	if ev.ShouldNotify {
		t.Fatal("17:07 re-arm must not itself notify")
	}
	if s.Snapshot().NotificationSent {
		t.Fatal("17:07 should clear notificationSent after 3 readings above 100W")
	}
	if ev.ConsecutiveRearmReadings != 0 || s.Snapshot().ConsecutiveRearmReadings != 0 {
		t.Fatalf("17:07 should reset rearm counter after firing, got %d", ev.ConsecutiveRearmReadings)
	}
	if !s.Snapshot().HasSeenHeatingThisCycle {
		t.Fatal("re-arm must keep hasSeenHeatingThisCycle so the real end can notify")
	}

	// 17:08–17:10: still running, no notify.
	for _, pwr := range []float64{372.1, 364.2, 370.0} {
		ev = s.ApplyReading(pwr, th)
		if ev.Phase != PhaseCooling || ev.ShouldNotify || s.Snapshot().NotificationSent {
			t.Fatalf("17:08-10 at %.1fW: phase=%s notify=%v sent=%v", pwr, ev.Phase, ev.ShouldNotify, s.Snapshot().NotificationSent)
		}
	}

	// 17:11–17:13: drop to 1.6W; notify on the 3rd finished reading (~17:13).
	ev = s.ApplyReading(1.6, th)
	if ev.Phase != PhaseFinishing || ev.ShouldNotify || ev.ConsecutiveLowReadings != 1 {
		t.Fatalf("17:11: phase=%s notify=%v consec=%d", ev.Phase, ev.ShouldNotify, ev.ConsecutiveLowReadings)
	}
	ev = s.ApplyReading(1.6, th)
	if ev.ShouldNotify || ev.ConsecutiveLowReadings != 2 {
		t.Fatalf("17:12: notify=%v consec=%d", ev.ShouldNotify, ev.ConsecutiveLowReadings)
	}
	ev = s.ApplyReading(1.6, th)
	if ev.Phase != PhaseFinishing || !ev.ShouldNotify || ev.ConsecutiveLowReadings != 3 {
		t.Fatalf("17:13 should notify: phase=%s notify=%v consec=%d", ev.Phase, ev.ShouldNotify, ev.ConsecutiveLowReadings)
	}
}

func TestRearmDisabledWhenZero(t *testing.T) {
	s := NewState()
	th := s8Thresholds()
	th.RearmReadings = 0
	s.ApplyReading(6.2, th)
	s.ApplyReading(450, th)
	s.ApplyReading(6, th)
	s.ApplyReading(6, th)
	ev := s.ApplyReading(6, th)
	if !ev.ShouldNotify {
		t.Fatal("expected initial notify")
	}
	s.MarkNotificationSent()

	// Four minutes above cooling threshold still must not re-arm when disabled.
	for _, pwr := range []float64{316, 377, 377, 370} {
		ev = s.ApplyReading(pwr, th)
		if ev.ShouldNotify || !s.Snapshot().NotificationSent || ev.ConsecutiveRearmReadings != 0 {
			t.Fatalf("disabled rearm at %.0fW: notify=%v sent=%v rearm=%d", pwr, ev.ShouldNotify, s.Snapshot().NotificationSent, ev.ConsecutiveRearmReadings)
		}
	}
	// Then a drop must not notify either, because the flag is still set.
	s.ApplyReading(1.6, th)
	s.ApplyReading(1.6, th)
	ev = s.ApplyReading(1.6, th)
	if ev.ShouldNotify {
		t.Fatal("disabled rearm should not notify at the later finish")
	}
}
