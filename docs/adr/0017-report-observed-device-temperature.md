# Report observed device temperature on the Flex companion

## Decision

Use RouterOS's read-only [system health
table](https://manual.mikrotik.com/docs/cli-reference/system/health/) with a
fixed `name,value,type` projection. Accept a single explicit
`board-temperature` (including numbered board sensors), or
`cpu-temperature` only when there is no board sensor row. Require type
`C` and a finite decimal reading within a broad sanity range of
−100 to 200 °C. An invalid or ambiguous reading from the selected
sensor class is unavailable, not a reason to choose a different sensor.
An unqualified temperature may refer to another component; SFP and
other component sensors are not used as a device reading.

The bounded API-SSL poll shares health rows with the existing PoE budget
lookup when applicable. Otherwise the optional health query is last and
does not change polling status or the accounting sample on failure.
Store only the latest fresh observation, as for other live telemetry.

Send numeric `general_temperature` and `has_temperature: true` on the
adopted, measured Flex only. Unknown or stale readings send
`has_temperature: false` and no value, clearing the prior display. No
temperature is synthesized, duplicated on the gateway, or used to
configure either device. No new setting or retention is added.

## Evidence and limits

An isolated synthetic inform on UniFi Network 11.1.61 displayed 42 °C on
the Flex. The gateway display and physical RouterOS sensor read have
not been verified. Sensor availability and controller rendering vary
by device and firmware.
