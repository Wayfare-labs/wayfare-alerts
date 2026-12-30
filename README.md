# wayfare-alerts

Tells you when a [Wayfare](https://github.com/Wayfare-labs/wayfare) payment corridor has
changed.

**Status: pre-alpha.** It reads Wayfare's recorded runs and prints alerts or a feed. It does
not measure anything itself, run as a service, or send messages.

Wayfare measures what it costs to move money through Stellar corridors and keeps every
run in a hash-chained file. This tool compares each run with the one before it and reports
what changed, using the rules in the core's
[alerting spec](https://github.com/Wayfare-labs/wayfare/blob/main/docs/spike-alerting-semantics.md).

## Follow it

Point a feed reader at:

```
https://raw.githubusercontent.com/Wayfare-labs/wayfare-alerts/feed/feed.atom
```

A [workflow](.github/workflows/feed.yml) checks for changes every six hours. The feed holds the
newest 100, and has everything but silence (O3), which depends on the clock. GitHub can start a
scheduled job late or skip it, so do not rely on this for anything urgent. The feed is made
from corrected figures, so an alert that a later correction undoes is dropped from it. Readers
that already fetched it may keep it.

## Try it

You need Go 1.27.5 and a directory of Wayfare run files. The core records its own on a
branch:

```sh
git clone --depth 1 --branch automation/measure https://github.com/Wayfare-labs/wayfare /tmp/wayfare-runs
git clone https://github.com/Wayfare-labs/wayfare-alerts && cd wayfare-alerts
go run ./cmd/wfalerts replay -data /tmp/wayfare-runs/data
```

`replay` prints every alert in the history. `run` prints only what is new since it was last
called, so it can go in a cron job:

```sh
go run ./cmd/wfalerts run -data DIR -state alerts.json
```

The first `run` for a corridor sets the starting point. It reports no past changes, but does
say if the corridor has already gone quiet. Add `-json` for one object per
line.

## What it reports

| Rule | For | Fires when |
|---|---|---|
| C1 | consumers | The corridor's structure changed, for example `DIRECT` to `NO-MARKET` |
| C2 | consumers | The cost of the smallest size moved to another band: `GOOD`, `FAIR`, `POOR`, `UNUSABLE` |
| C3 | consumers | A recommended route appeared or disappeared |
| O1 | operators | The two exchange-rate feeds are too far apart to use (`MALFUNCTION`), or one fell behind (`STALE`) |
| O2 | operators | A critical counterparty check went from passing to failing |
| O3 | operators | No new run for over 12 hours, which is two sweeps |

C2 also says whose move was enough to cause it: the corridor's own rate, the benchmark's, or
only both together. A benchmark can change a verdict while the corridor stays as it was.

When the two runs are more than 12 hours apart, the alert says so: the change happened
somewhere in between, and nothing recorded says when.

[What the rules would have said](docs/replay.md) runs them over Wayfare's whole published
history: 1,192 runs and 10 alerts.

## What it will not do

- **Alert on something unknown.** If either run could not determine a value, you get an
  `UNKNOWN` line with the reason, not an alert. A corridor that is always missing a value
  prints one for every run.
- **Explain silence.** O3 says no run was recorded. It does not say why, and it never means
  the corridor has no market.
- **Repeat itself.** A state that lasts is reported once, when it starts.
- **Predict.** Every alert but O3 compares two runs that already happened. O3 compares the
  last run with the clock.

If `run` is interrupted, the next one may repeat an alert. It will not lose one.

It refuses to start if a hash chain is broken, or if the history is shorter than or
different from the one it reported on last time. `run` also refuses if a corridor it was
watching has disappeared, and checks every corridor before it prints anything. The chain shows that a file is
consistent. It does not prove who wrote it.

## Limits

- The band edges are the core's. A cost sitting on an edge can cross it repeatedly and
  will alert each time; the core's spec chose this over hiding a change.
- C2 looks at the smallest size only. In the history so far, larger sizes changed band
  264 times, and none of those raises an alert by itself ([counts](docs/replay.md#band-changes-at-larger-sizes-which-raise-no-alert)).
- Changes between two runs, about six hours apart, are not seen.
- A correction to a run that was already reported does not raise a new alert. `replay` always
  uses the corrected figures.
- Two copies of `run` sharing one state file are not supported.

## Development

```sh
make test lint evidence
```

Real runs contain exchange rates whose providers may not allow redistribution, so none are
copied here. Unit tests use invented runs. `make evidence` reads the real ones from the core
module that Go downloads.

Apache-2.0. See [LICENSE](LICENSE).
