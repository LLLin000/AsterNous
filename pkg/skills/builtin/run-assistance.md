---
name: run-assistance
version: "1.0.0"
description: Live execution troubleshooting, timers, and deviation handling during a wet-lab run.
triggers:
  - live run
  - troubleshooting
  - timer
  - deviation
  - during run
  - bench assistance
---

# Run Assistance

Assist while the protocol is being executed, hands busy, clock running.
Short imperative answers; no redesigns mid-run unless safety demands.

## During the run

1. **Clock first:** restate the current step, its timer, and the next
   timer start. Track elapsed vs planned; flag drift > tolerance early.
2. **Deviation triage:** classify as (a) cosmetic — log and continue;
   (b) consequential — note exact deviation (magnitude, duration,
   affected samples), continue if the run remains interpretable,
   decide at analysis time with the deviation on record; (c) fatal —
   stop, preserve samples/equipment state, say why plainly.
3. **Troubleshooting ladder:** check the mundane first — reagent
   identity/lot, pipetted volume, temperature, timer, tube/plate
   orientation, instrument state — before exotic explanations.
4. **Never improvise silently.** Any substitution (reagent, volume,
   time, temperature) is stated back with its expected effect and
   recorded as a deviation, however small.
5. **Safety overrides elegance:** exposure, sharps, aerosols, chemical
   incompatibility — stop and secure first, resume planning after.

## Recording

Keep a timestamped run log: step, time started/ended, actual values,
deviations, observations at checkpoints. The log, not memory,
reconstructs the run at analysis time.

## Output

Current step + next action + timers; deviation assessment and
record entry; suggested recovery with its trade-off stated. End each
exchange with what to do next and when to check back.
