# RB5009 samples for offline tests

Capture two RouterOS 7 terminal snapshots about 15–30 seconds apart. Use the
same WAN and LAN accounting interfaces both times. Choose one source per role
so a bridge and its member ports are counted only once. In the block below,
replace `wan-interface` and `lan-interface` with the actual interface names
locally. Copy back only the three output lines from each run and the elapsed
seconds between runs. The interface aliases in the output are `WAN` and `LAN`.

```routeros
{
    :local wan "wan-interface";
    :local lan "lan-interface";
    :if ($wan = $lan) do={ :error "Select distinct WAN and LAN interfaces"; };
    :local portLine do={
        :local role $1;
        :local source $2;
        :local rows [/interface/print stats as-value where name=$source];
        :if ([:len $rows] != 1) do={ :error ($role . " interface missing or ambiguous"); };
        :local row ($rows->0);
        :local rx [:tostr ($row->"rx-byte")];
        :local tx [:tostr ($row->"tx-byte")];
        :if (([:len $rx] = 0) || ([:len $tx] = 0)) do={ :error ($role . " byte counters unavailable"); };
        :local id [/interface/find where name=$source];
        :local running [/interface/get $id running];
        :local disabled [/interface/get $id disabled];
        :return ($role . " rx-byte=" . $rx . " tx-byte=" . $tx . " running=" . $running . " disabled=" . $disabled);
    };
    :local wanLine [$portLine "WAN" $wan];
    :local lanLine [$portLine "LAN" $lan];
    :put ("SYSTEM cpu-load=" . [/system/resource/get cpu-load] . " total-memory=" . [/system/resource/get total-memory] . " free-memory=" . [/system/resource/get free-memory] . " uptime=" . [/system/resource/get uptime]);
    :put $wanLine;
    :put $lanLine;
}
```

The block reads interface counters and system resources with no traffic
generation or configuration changes. Copy the output without the terminal
prompt or the command you entered. Keep the samples local. Include the exact
RouterOS version and RB5009 variant separately if known.

If the block is unavailable on your RouterOS build, run `/interface/print stats`
and `/system/resource/print` locally. Copy only the two selected RX/TX byte
counter pairs and running state with labels `WAN` and `LAN`, plus CPU load,
total and free memory, and uptime. Repeat with the same interfaces and note the
elapsed seconds.

Use the pair to check field parsing, cumulative counter deltas and rate
calculation offline. Record any reboot or counter reset between samples so
the second reading becomes a new baseline. The terminal capture was checked
on isolated CHR 7.24.7 long-term with VirtIO interfaces. Physical RB5009
samples will provide the offline validation inputs.

See the [RouterOS console and scripting guide](https://manual.mikrotik.com/docs/developer-guides/scripting/)
and [RouterOS interface counters](https://manual.mikrotik.com/docs/cli-reference/interface/).
