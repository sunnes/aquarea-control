# Dashboard switches

Besides power and mode, the Heat pump card has two switches (ESP firmware with `/api/quiet` and `/api/heater`;
they are hidden with older firmware):

- **Quiet** (service manual 12.14): the outdoor fan runs 80 rpm slower (at least 200 rpm): less noise, a
  little less output. The state comes from the status flags. On this panel OFF/ON keeps it.
- **Heater** (heater switch, manual 12.9.1): allows the 3 kW backup heater to help with heating when the
  outdoor temperature is below "Backup heater on below outdoor temp". The state comes from the last command.

Neither changes power or mode, and neither ends a running task. After any applied change the app reads the
heat pump again 5 s later.

[← README](../README.md)
