# Privileges

If you are running the exporter as unprivileged user, but need to execute the
FreeIPMI tools as root (as is likely necessary to access the local IPMI
interface), you can do the following:

**NOTE:** Make sure to adapt all absolute paths to match your distro!

  1. Add sudoers files to permit the following commands
     ```
     ipmi-exporter ALL = NOPASSWD: /usr/sbin/ipmimonitoring,\
                                   /usr/sbin/ipmi-sensors,\
                                   /usr/sbin/ipmi-dcmi,\
                                   /usr/sbin/ipmi-raw,\
                                   /usr/sbin/bmc-info,\
                                   /usr/sbin/ipmi-chassis,\
                                   /usr/sbin/ipmi-sel
     ```
  2. In your module config, override the collector command with `sudo` for
     every collector you are using and add the actual command as custom
     argument. Example for the "ipmi" collector:
     ```yaml
     collector_cmd:
       ipmi: /usr/bin/sudo
     custom_args:
       ipmi:
       - "/usr/sbin/ipmimonitoring"
     ```
     See also the [sudo example config](../ipmi_local_sudo.yml).

**NOTE:** The exporter passes the FreeIPMI configuration to these commands on
standard input. If `sudo` is set up to log input (`log_input` or `log_stdin`),
its I/O logs will contain that configuration, including the password if the
module sets one. In that case, turn input logging off for the exporter user, and
do not turn it on for the commands above with the `LOG_INPUT` tag or per-command
`Defaults`, which take precedence:

```
Defaults:ipmi-exporter !log_input
```

This does not apply to `sudo-rs`. It has no input logging and prints an error
for this setting on every run, which breaks some collectors.

Note that no elevated privileges are necessary for getting remote metrics.
