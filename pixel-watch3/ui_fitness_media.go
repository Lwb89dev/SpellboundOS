//go:build linux

package main

import (
	"fmt"
	"strings"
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

func watchToggleLabel(on bool) string {
	if on {
		return "ON"
	}
	return "OFF"
}

func drawWatchButton(c *Canvas, x, y, width int, label string, enabled bool) {
	c.FillRect(x-width/2, y-24, width, 48, colorSurface)
	color := colorMuted
	if enabled {
		color = colorWhite
	}
	c.DrawText(x-(len(label)*12-2)/2, y-7, label, 2, color)
}

func (u *WatchUIShell) planWorkoutTap(x, y int, profile WorkoutProfile) func() {
	workouts := u.rt.workouts
	if workouts == nil || x < -120 || x >= 120 || y < 36 || y >= 84 {
		return nil
	}
	active := workouts.activeSummary()
	return func() {
		var err error
		switch {
		case active == nil:
			_, err = workouts.Start(profile, "")
		case x >= 0:
			_, err = workouts.Finish()
			if err == nil {
				u.setToast("WORKOUT SAVED")
			}
		case active.State == "paused":
			err = workouts.Resume()
		default:
			err = workouts.Pause()
		}
		if err != nil {
			u.setToast("WORKOUT ERROR")
		}
	}
}

func renderWorkoutScreen(c *Canvas, cx, cy, radius int, profile WorkoutProfile, active *WorkoutSession, sensors SensorSnapshot) {
	c.DrawArc(cx, cy, radius, 6, 1, colorGreen)
	c.DrawTextCentered(cy-126, "WORKOUT", 2, colorGreen)
	if active == nil {
		c.DrawTextCentered(cy-76, strings.ToUpper(strings.ReplaceAll(string(profile), "_", " ")), 3, colorWhite)
		c.DrawTextCentered(cy-23, "SWIPE UP OR DOWN TO CHOOSE", 2, colorMuted)
		drawWatchButton(c, cx, cy+60, 240, "START", true)
		return
	}
	c.DrawTextCentered(cy-90, strings.ToUpper(strings.ReplaceAll(string(active.Profile), "_", " ")), 2, colorMuted)
	c.DrawTextCentered(cy-58, fmt.Sprintf("%02d:%02d", active.MovingSec/60, active.MovingSec%60), 4, colorWhite)
	c.DrawTextCentered(cy+2, watchFitnessLabel(sensors), 2, colorWhite)
	label := "PAUSE"
	if active.State == "paused" {
		label = "RESUME"
	}
	drawWatchButton(c, cx-60, cy+60, 112, label, true)
	drawWatchButton(c, cx+60, cy+60, 112, "FINISH", true)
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

func (u *WatchUIShell) planMediaTap(x, y int) func() {
	media := u.rt.media
	if media == nil || x < -150 || x >= 150 || y < 36 || y >= 84 {
		return nil
	}
	button := watchMediaButtons(media.Status().Remote)[(x+150)/100]
	if button.cmd == 0 {
		return nil
	}
	return func() {
		if err := media.SendRemoteCommand(button.cmd, button.arg); err != nil {
			u.setToast("MEDIA UNAVAILABLE")
		}
	}
}

func renderMediaScreen(c *Canvas, cx, cy, radius int, status MediaStatus) {
	c.DrawArc(cx, cy, radius, 6, 1, colorRose)
	c.DrawTextCentered(cy-126, "PHONE MEDIA", 2, colorRose)
	remote := status.Remote
	if remote.App == "" && remote.Capabilities == 0 {
		c.DrawTextCentered(cy-24, "NO MEDIA SESSION", 2, colorMuted)
		return
	}
	c.DrawTextCentered(cy-72, truncateASCII(nonEmpty(remote.Title, remote.App), 18), 3, colorWhite)
	c.DrawTextCentered(cy-30, truncateASCII(remote.Artist, 24), 2, colorMuted)
	c.DrawTextCentered(cy+2, strings.ToUpper(mediaStateName(remote.State)), 2, colorMuted)
	for i, button := range watchMediaButtons(remote) {
		drawWatchButton(c, cx+(i-1)*100, cy+60, 92, button.label, button.cmd != 0)
	}
}
