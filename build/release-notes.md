Tray app, settings window and command line tool for the AirPods USB dongle, for Linux and Windows. This release follows dongle firmware 0.2.1.

New in 0.8.1:

- **Battery health** for AirPods Pro 3 on AirPods firmware 9B47: charge cycles, reported capacity, temperatures and charging time of each earbud and the case, right below the batteries or with `airpods battery-health`. The AirPods decide when they make such a report, so the values fill in over time; a dash means not reported yet. A report read here is gone from the AirPods, so LibrePods on a phone no longer gets it. Needs dongle firmware 0.1.79.
- **Search:** the magnifier at the top, or Ctrl+F, finds a setting and takes you to it.
- **Game mode buffer can be saved with audio open.** The app offers to disconnect the AirPods, save, and connect them again.
- **The header says why a charge is held**, at a limit or by Optimized Battery Charging. Needs dongle firmware 0.1.77.
- **The batteries window has a title bar**, so it can be moved. A reading under a minute old no longer shows an age.
- **Fixed: the reconnect policy could stay on "Unknown".** It is read again when the dongle comes back.
- **The debug log says more:** each step of a battery report, the reconnect policy, and which settings the AirPods reported.
- **Connect automatically** can now be chosen when the AirPods have not reported it. Dongle firmware 0.2.1 and older refuses that, and the app then says so.

New in 0.8.0:

This release catches up with dongle firmware 0.2.0. Older dongle firmware keeps working; what it lacks is hidden in the app and explained by the command.

- **Game mode buffer:** choose 15, 30 or 60 ms under Game mode, or with `airpods game-buffer`. 60 ms is the default and the steadiest, 15 ms has the least delay. The dongle saves it only while nothing is playing. Needs firmware 0.1.78.
- **Restart audio:** a button under Game mode, and `airpods restart-audio`, for AAC-ELD sound that keeps glitching. Use it while music is playing and the microphone is off.
- **Charge to full once:** asks AirPods Pro 3 on AirPods firmware 9B47 to charge past the optimized limit within four hours, in the app or with `airpods charge-to-full`. Needs firmware 0.1.79. The AirPods do not confirm it.
- **`airpods battery`** shows the AirPods' own battery report, with the reason when a charge is held at a limit.
- **Fixed: needless settings reads with new firmware.** It reports the case lid and Conversation Awareness in the status, and the app took each change for a new ability of the AirPods.
- **Built with Go 1.26.12**, which fixes three vulnerabilities in the network code the update check uses. They also kept 0.7.3 from being published, so its change is new here too.

New in 0.7.3:

- **Check for updates moved to About**, right under the app version and the dongle firmware version, with the update status and buttons below it. It used to sit among the settings, far from the versions it checks. Its hint is shorter.

New in 0.7.2:

- **Fixed: "Update now" failed with "the release has no file for this system" after the app was restarted.** The app remembered the newest version it had seen, but not that release's files, so updating failed until the next check two hours later. It now finds the files from the version number. If you are on 0.7.0 or 0.7.1 and hit this, turn **Check for updates** off and on again, then update.
- **The update button only updates the app, and says so.** It is now called **Update app**. The dongle firmware is never flashed from here; when a newer firmware is out, About says so and **Firmware page** opens it, so you can flash it yourself.

New in 0.7.1:

- **Fixed: the Game Mode toggle could not be found.** It only appeared while the output was already AAC-ELD and playing, so it was almost never there. The Game mode switch in the settings window and the Game mode item in the tray menu are now always shown while the dongle is connected. Turning it on switches the output to AAC-ELD if it is not already, and turns Game Mode on as soon as playback starts, even with the window hidden. The row says what it is waiting for, and turning it off leaves the codec as it is.

New in 0.7.0:

- **Hearing accommodation presets.** `airpods hearing accommodations` reads the current phone and media accommodations and applies one of nine stock tunings (balanced / vocal / brightness, each in slight / moderate / strong) or builds an `audiogram` preset from your hearing profile. Phone and media accommodations can now be turned on or off independently.
- **Transparency balance.** `airpods experimental transparency set --balance` shifts transparency toward the left or right ear, and `transparency show` reports it.

New in 0.6.0:

- **`airpods diag --volume`** adds the dongle's physical volume to each diagnostic sample.
- **`airpods diag --pause-ble-scan`** pauses background BLE scanning for the length of a capture and always resumes it on exit.
- Diagnostic AAC-ELD inspection now goes through a typed client call instead of raw bytes.
- A build-time guard checks the client's opcode and capability constants against the dongle firmware protocol spec, so client/firmware drift is caught before release.

New in 0.5.1:

- **Fixed on Linux: one dongle with head-tracking firmware (0.1.70 and newer) showed up twice.** That firmware adds a second HID interface for motion data with the same USB serial. The app listed the dongle twice in the dongle picker, said "Several dongles are plugged in", and `airpods` failed with "Expected exactly one matching Pico HID interface". The app also said the firmware could not disconnect, because it never reached the dongle. Only the control interface is now counted. Windows was not affected.

New in 0.5.0:

- **Game Mode without the experimental switch:** a Game mode switch on the main settings page (Playback card) and a Game mode item in the tray menu. Both show where it got to, such as "waiting for playback", and only appear when the dongle supports it. `airpods game on|off` is unchanged.
- **Hold actions follow Apple's layout:** `1` is Siri and `5` is noise control, with the right AirPod in the low byte, matching the dongle firmware since 0.1.67. Same-action choices (`siri,siri`, `noise-control,noise-control`) now send the correct value.

One download per system, and each installs both programs: `airpods-tray`, the app, and `airpods`, the command line tool.

- **Linux:** the package for your distribution. It also installs the udev rule, the launcher and shell completions.
- **Windows:** the installer. Untick the app to install the command line tool alone, or run it with `/S /CLIONLY`. It puts `airpods` on your PATH unless you untick that.

Coming from the betas:

- `airpods-diag` is now `airpods diag`, with the same flags and the same output.
- The package replaces an installed `airpods-cli` package. On Arch with `airpods-cli` installed, the in-app update cannot answer pacman's question: run `sudo pacman -U` on the new package once and answer yes.

What has been tested:

- **Real hardware so far: only `airpods status` and settings reads on Linux**, and an older build of the app on Arch Linux.
- **Everything else has run only on a simulator or in containers.** That includes all writes, control commands, the hearing, hardware and experimental features, `airpods diag` and all of Windows. The installer has run under Wine only.

Before you install:

- GNOME needs the AppIndicator extension for the tray icon.
- The Windows installer is unsigned, so Windows SmartScreen may warn; choose "More info", then "Run anyway".
- Hearing Aid and Media Assist change how sound is presented, including how loud it is, and have never run on real AirPods. Read the warnings in the user guide and in `docs/CLI.md` first. If a change sounds wrong or too loud, take the AirPods out, then turn the mode off.

Run `airpods help` to get started with the command. Check downloads against `SHA256SUMS`.
