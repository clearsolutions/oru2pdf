# oru2pdf

Turns the vital signs an **EDAN GW1 gateway** sends as HL7 ORU messages into
**PDF reports**, one file per patient and moment, ready to be picked up by a
hospital document system or EMR.

    patient monitor --> EDAN GW1 gateway --(HL7 ORU over MLLP/TCP)--> oru2pdf --> PDF files

- Single Windows executable, no installer, no database, no runtime to install.
- Runs as a Windows service; survives restarts and an unreachable output share.
- Report text in English, French or Dutch.

Built against the *GW1 Gateway HL7 Interface Manual* v1.9. Tested with an
EDAN iX10 monitor and GW1 gateway.

> **Not a medical device.** oru2pdf only prints values it receives. It is not
> affiliated with or endorsed by EDAN. Use it at your own risk and validate it
> in your own environment before clinical use. See [LICENSE](LICENSE).

## Contents

- [Quick start](#quick-start)
- [When is a PDF written?](#when-is-a-pdf-written)
- [Configuration](#configuration)
- [Run as a Windows service](#run-as-a-windows-service)
- [Logging](#logging)
- [Robustness](#robustness)
- [Test without a gateway](#test-without-a-gateway)
- [Troubleshooting](#troubleshooting)
- [Build from source](#build-from-source)

## Quick start

1. Download `oru2pdf-vN.zip` from the
   [Releases](https://github.com/clearsolutions/oru2pdf/releases) page and
   unpack it to `C:\oru2pdf\` on the server (usually the gateway server itself).
2. Open `config.yaml` and check at least `output_dir` (where the PDFs go) and
   `language`. Every option is explained in the file.
3. Start it in a console to see what happens (Ctrl+C stops it):

       C:\oru2pdf\oru2pdf.exe -config C:\oru2pdf\config.yaml

4. In the GW1 **Config tool**: Configuration Manage -> Network Configuration ->
   Channel configuration -> add a channel with the IP of the machine running
   oru2pdf (`127.0.0.1` when it is the gateway server) and the port from
   `listen` (default `3360`). Save and restart the gateway.
5. Connect a monitor with an admitted patient. Within a minute the console
   shows `PDF written: ...` and the file is in `output_dir`.
6. Happy? Stop the console and [install it as a service](#run-as-a-windows-service).

If the gateway runs on another machine, open the `listen` port (TCP) in the
Windows firewall of the machine running oru2pdf.

## When is a PDF written?

The gateway sends three kinds of messages. oru2pdf recognises them by the OBR
code and handles them differently:

| Kind        | What it is                                            | PDF                                  |
|-------------|-------------------------------------------------------|--------------------------------------|
| `periodic`  | continuous vital signs, by default one message a minute | bundled per `interval`, see below    |
| `aperiodic` | a single measurement: NIBP, quick temperature, score  | immediately (`spot_immediate: true`) |
| `alarm`     | an alarm event (ORU^R40)                              | immediately (`include_alarms: true`) |

Periodic data, with `interval: 15m`:

| Moment                                                   | Report                                   |
|----------------------------------------------------------|------------------------------------------|
| first periodic message of a patient                      | **Initial report**, at once              |
| every `interval` while data keeps arriving               | report with the **latest value of every parameter** in that window |
| no data for `idle_close` (monitor off, connection lost)  | **Final report** with what was not reported yet, at once |
| the patient is discharged on the monitor (`ADT^A03`), or the monitor starts reporting another patient, or none | **Final report** for the previous patient, at once |
| the service is stopped                                   | report for everything not reported yet   |

A report is a snapshot (one row per parameter), not a list of every message.
A patient who is closed and later sends data again starts with a new initial
report. With `interval: 0` every message gets its own PDF.

### One PDF per patient (`work_dir`)

Set `work_dir` to get **one PDF per patient** instead of one per interval.
Every periodic report in the table above then becomes a page of the same PDF:

- While the patient is on the monitor the PDF lives in a subfolder of
  `work_dir` as `current.pdf`, rebuilt with every new page. Nothing appears in
  `output_dir` yet.
- When the patient is closed (no data for `idle_close`, or the monitor reports
  another patient or none) the PDF is written to `output_dir` and the
  subfolder is removed. `{date}` and `{time}` in the file name are the
  **start** of the monitoring.
- Stopping the service does not close the PDF: after a start the same PDF
  continues, as long as data arrives again within `idle_close`.
- Single measurements and alarms still get a PDF of their own, at once. Set
  `spot_in_report: true` to add them as pages to the patient's PDF instead;
  a monitor that measures NIBP every 10 minutes otherwise gives six extra
  files an hour. A measurement taken before the first periodic data opens the
  PDF. When no periodic data follows, the measurements of that patient are
  delivered together as one PDF after `idle_close` (or at once on a discharge
  on the monitor), so such a PDF arrives later than without this option.
- Give `idle_close` a margin of a few send intervals (for example `30m`): a
  single missed message then does not split the PDF, and a discharge on the
  monitor still closes it at once.

Every page is saved to disk (`pages.jsonl`) before the PDF is rebuilt, so a
crash or power loss costs at most the page that was being written. A patient
monitored for 48 hours at `interval: 15m` gives about 190 pages.

### Patient ID and visit number

The patient ID is read from PID-3 (`{pid}`) and the visit number from PV1-19
(`{visit}`). They are never mixed up: a patient admitted with a visit number
only gets a file name like `P_V12345678_...`, with `{pid}` left empty. Both
numbers are printed in the report.

Staff sometimes scan the visit barcode into the patient ID field or the other
way round. If the two numbers have a different, fixed length in your hospital,
set `patient_id_length` and `visit_id_length`: a number with the length of the
other field is then moved to where it belongs (or the two are swapped). A
number that fits neither length is left where the monitor put it.

Messages **without a patient ID and visit number** (monitor measuring while nobody is admitted)
produce no PDF by default, only a `WARN` line in the log. Set
`write_without_patient: true` to write them anyway; `{pid}` in the file name
then becomes `device-<device id>`.

Patients **without a name** (number typed or scanned on the monitor but not
found in the hospital system) get a PDF with `unknown` as `{name}`. Set
`write_without_name: false` to write no PDF for them, so every report carries
both a number and a name.

## Configuration

All settings are in `config.yaml`. `oru2pdf.exe -example-config` prints a fresh
template. Restart oru2pdf after a change.

| Setting                 | Default                                   | Meaning |
|-------------------------|-------------------------------------------|---------|
| `listen`                | `0.0.0.0:3360`                            | address and port the gateway sends to |
| `output_dir`            | (required)                                | folder for the PDFs; may be a network share |
| `fallback_dir`          | empty                                     | local folder used while `output_dir` is unreachable |
| `filename`              | `P{pid}_V{visit}_{name}_{date}_{time}_{kind}.pdf` | file name template, see below |
| `patient_id_length`, `visit_id_length` | `0`, `0` = no check        | expected length of the two numbers; used to correct a number scanned into the wrong field, see [above](#patient-id-and-visit-number) |
| `language`              | `en`                                      | report text: `en`, `fr` or `nl` |
| `interval`              | `0`                                       | how often periodic data is reported (`15m`, `1h`, `0` = every message) |
| `idle_close`            | `2m`                                      | no data for this long closes the patient with a final report; `0` = off. Must be longer than the gateway's send interval, preferably a few times |
| `spot_immediate`        | `true`                                    | single measurements and alarms get their own PDF at once |
| `spot_in_report`        | `false`                                   | with `work_dir`: single measurements and alarms become pages of the patient's PDF instead of a PDF each |
| `include`               | empty = everything                        | only these parameters (MDC name or code) |
| `skip_waveforms`        | `true`                                    | leave waveform rows out |
| `include_alarms`        | `true`                                    | write PDFs for alarm events |
| `write_without_patient` | `false`                                   | write PDFs for messages without a patient ID and visit number |
| `write_without_name`    | `true`                                    | write PDFs for patients without a name |
| `raw_dir`               | empty                                     | keep every received message as `.hl7`; needed to recover after a restart |
| `raw_keep_days`         | `7`                                       | delete raw files older than this; `0` = keep forever |
| `work_dir`              | empty = one PDF per interval              | local folder for the running PDF per patient, see [above](#one-pdf-per-patient-work_dir) |
| `work_keep_days`        | `7`                                       | delete leftover folders in `work_dir` older than this; `0` = never |
| `log_file`              | empty = console only                      | log file |
| `log_max_mb`, `log_keep`| `20`, `5`                                 | log rotation |
| `debug`                 | `false`                                   | log full raw messages and every observation |

The `config.yaml` in the zip sets `interval: 15m` and the folders under
`C:\oru2pdf\`.

**File name placeholders:** `{pid}` (patient ID) `{visit}` (visit number) `{name}` `{lastname}` `{firstname}` `{bed}`
`{dept}` `{device}` `{date}` `{time}` (moment the PDF is made, `YYYYMMDD` /
`HHMMSS`) `{kind}` (`periodic` / `aperiodic` / `alarm`) `{msgid}`. Characters
Windows does not allow in file names become `_`. If the name already exists,
`-1`, `-2`, ... is added.

**Language:** only the fixed texts of the report are translated. Parameter
names and units are printed as the monitor sends them (for example
`PULS RATE`, `BEAT_PER_MIN`), and `{kind}` in file names stays English.

## Run as a Windows service

In a console **as Administrator**:

    C:\oru2pdf\oru2pdf.exe install -config C:\oru2pdf\config.yaml

The service is called `oru2pdf`, starts with Windows and is restarted 10
seconds after a crash. Other commands:

    C:\oru2pdf\oru2pdf.exe stop
    C:\oru2pdf\oru2pdf.exe start
    C:\oru2pdf\oru2pdf.exe uninstall

Use the full path (PowerShell does not run a program from the current folder
by name alone) and a console **as Administrator**.

- After changing `config.yaml`: `stop`, then `start`.
- To upgrade: `stop`, replace `oru2pdf.exe`, `start`. Keep your own
  `config.yaml`. The first log line shows the running version
  (`oru2pdf vN started`).

A service has no console, so keep `log_file` set.

## Logging

One line per event: connection, message received (type, control ID, patient,
bed, number of observations), ACK sent, PDF written. `WARN` and `ERROR` lines
tell what went wrong and what happened to the data. The log file is rotated at
`log_max_mb` (`oru2pdf.log.1` ... `.5`).

## Robustness

- **Restart or crash:** single measurements and alarms are written at once and
  are never lost. With `raw_dir` set, the periodic messages that were not yet
  in a PDF are read back at startup, so nothing is lost and nothing is
  reported twice.
- **`output_dir` unreachable** (share down): with `fallback_dir` set, PDFs are
  written there and moved to `output_dir` automatically once it is back
  (checked every minute). Without `fallback_dir` the PDF is lost and an
  `ERROR` is logged.
- **`work_dir`:** open PDFs survive a restart. If a PDF can be written to
  neither `output_dir` nor `fallback_dir`, its folder stays in `work_dir` and
  is delivered at the next start. Files in `fallback_dir` are never deleted
  automatically.
- **Many monitors:** every connection is handled on its own; a bad message
  only closes that connection. Patients are kept apart by patient ID, else by visit number, else by
  department + bed, else by device ID.

## Test without a gateway

The zip contains three sample messages in `testdata\` (periodic, NIBP, alarm,
with a fictitious patient). Send them to a running oru2pdf:

    oru2pdf.exe -send testdata -to 127.0.0.1:3360

`-send` takes one `.hl7` file or a folder and prints the ACK for each message;
`-delay` sets the pause between files. With `raw_dir` set you can replay real
messages from your own gateway the same way.

## Troubleshooting

| Symptom | Check |
|---------|-------|
| Nothing in the log when the monitor measures | Is the channel in the gateway Config tool pointing at the right IP and port, and was the gateway restarted? Is the port open in the firewall? |
| `no patient ID or visit number, no PDF` | No patient is admitted on the monitor (PID-3 and PV1-19 both empty). Admit one, or set `write_without_patient: true`. |
| `listen ...: bind: Only one usage of each socket address` | Another program (or a second oru2pdf) already uses the port. |
| `write PDF in ...: ... using fallback_dir` | `output_dir` is not reachable or not writable for the service account. A service running as Local System cannot reach most network shares; run it under an account that can. |
| Reports arrive later than expected | Periodic data is bundled per `interval`. Use a shorter interval or `0`. |
| Report in the wrong language | Set `language` in `config.yaml` and restart. |

## Build from source

Needs Go 1.26 or newer.

    go test ./...
    GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o oru2pdf.exe .

`./build.sh` runs the checks, builds the Windows executable and packs
`oru2pdf-vN.zip` (version from `const version` in `main.go`).

## License

[MIT](LICENSE). Uses [go-pdf/fpdf](https://github.com/go-pdf/fpdf) (MIT) and
[yaml.v3](https://github.com/go-yaml/yaml) (MIT / Apache 2.0).
