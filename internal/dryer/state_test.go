package dryer

import "testing"

func defaults() Thresholds {
	return Thresholds{
		RunningThreshold: 800,
		HeatingThreshold: 1500,
		OffThreshold:     50,
		CoolingThreshold: 100,
		CooldownReadings: 3,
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
	s.ApplyReading(20, th) // finishing 1/3
	s.ApplyReading(20, th) // finishing 2/3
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
	if !snap.IsFirstCheck || snap.NotificationSent || snap.HasSeenHeatingThisCycle || snap.PreviousPower != 0 {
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
