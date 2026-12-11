//go:build linux

package main

import (
	"fmt"
)

var watchWorkoutProfiles = [...]WorkoutProfile{
	WorkoutWalking, WorkoutRunning, WorkoutHiking, WorkoutCycling,
	WorkoutIndoorRunning, WorkoutIndoorCycling, WorkoutStrength, WorkoutGeneral, WorkoutCustom,
}

func watchFitnessLabel(s SensorSnapshot) string {
	heart, steps := "-- BPM", "-- STEPS"
	if s.HasHeartRate {
		heart = fmt.Sprintf("%d BPM", s.HeartRateBPM)
	}
	if s.HasSteps {
		steps = fmt.Sprintf("%d STEPS", s.Steps)
	}
	return heart + "  " + steps
}

type watchMediaButton struct {
	label string
	cmd   uint8
	arg   int32
}

func watchMediaButtons(remote RemoteMediaState) [3]watchMediaButton {
	buttons := [3]watchMediaButton{{label: "PREV"}, {label: "PLAY"}, {label: "NEXT"}}
	if remote.Capabilities&MediaCapSkip != 0 && remote.Kind != MediaKindMusic {
		buttons[0] = watchMediaButton{"-15S", MediaCmdSkipBack, 15}
		buttons[2] = watchMediaButton{"+30S", MediaCmdSkipFwd, 30}
	} else {
		if remote.Capabilities&MediaCapPrev != 0 {
			buttons[0].cmd = MediaCmdPrev
		}
		if remote.Capabilities&MediaCapNext != 0 {
			buttons[2].cmd = MediaCmdNext
		}
	}
	if remote.State == MediaStatePlaying {
		buttons[1].label = "PAUSE"
		if remote.Capabilities&MediaCapPause != 0 {
			buttons[1].cmd = MediaCmdPause
		}
	} else if remote.Capabilities&MediaCapPlay != 0 {
		buttons[1].cmd = MediaCmdPlay
	}
	return buttons
}
