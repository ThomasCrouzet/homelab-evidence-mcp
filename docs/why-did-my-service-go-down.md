# Why did my service go down?

Your monitor says that a service was down at 02:14. It does not say why. This
page shows how to find the sequence of events, first by hand and then with one
question to an AI agent.

The examples use Docker and systemd. Replace `media` with the name of your
container.

## 1. Set the time window

Write down the last good check and the first bad check. Start 15 minutes before
the last good check. The cause is usually before the alert.

## 2. Read the container state

```bash
docker inspect media --format 'exit={{.State.ExitCode}} oom={{.State.OOMKilled}}
finished={{.State.FinishedAt}} restarts={{.RestartCount}}'
```

| Exit code | Usual meaning |
| --- | --- |
| `0` | The process ended normally. Look for a job or a person that stopped it |
| `1` | The application failed. Read its logs |
| `126` or `127` | The command cannot run or does not exist. Check the image |
| `137` | The process got `SIGKILL`. Look for a memory limit or a slow stop |
| `143` | The process got `SIGTERM`. Something asked it to stop |

`finished` is in UTC. Convert it before you compare it with your local logs.
`restarts` counts the automatic restarts of this container. If you create the
container again, Docker starts a new count and deletes the old logs.

## 3. Read the logs of the window

```bash
START=2026-07-25T02:00:00
END=2026-07-25T02:20:00
docker logs --timestamps --since "$START" --until "$END" media
docker events --since "$START" --until "$END" --filter container=media
```

Docker keeps only recent events. For an older incident, you need a log store
such as Loki.

## 4. Look at the host

```bash
START="2026-07-25 02:00"
END="2026-07-25 02:20"
sudo journalctl --since "$START" --until "$END" -p warning
sudo journalctl --since "$START" --until "$END" _TRANSPORT=kernel |
  grep -iE 'out of memory|oom-kill'
journalctl --list-boots
df -h
df -i
```

Use `sudo` for `journalctl`. Without it, a normal user can miss the system
messages, and an empty result proves nothing. Do not use `journalctl -k` here:
it reads only the current boot, so it misses the incident if the host restarted.

These commands show system warnings, memory kills, restarts, full disks, and
exhausted inodes. A full disk often stops several services at the same time.

## 5. Look at the dependencies

If more than one service failed, look for what they share: the DNS server, the
reverse proxy, the database, the network storage, or the tunnel. Test the DNS
server first. When it fails, everything looks broken.

Also check your alert path. If your alerts leave through the network that
failed, you get no message.

## 6. Look at the jobs

Compare the time with your backup, your updates, and your scheduled tasks. A
backup that starts at 02:00 and a failure at 02:14 are a good first lead.

## 7. Write the timeline

Put the facts in time order before you decide. Two events that are near in time
are not always cause and effect.

## Do it with one question

`homelab-evidence-mcp` lets an AI agent collect this timeline. It reads your
existing tools with `GET` requests and changes nothing. This is the result of
the public demo, with fictional data:

| Time (UTC) | Source | Evidence |
| --- | --- | --- |
| 02:05 | Gatus | Media app check: success, status 200 |
| 02:12 | Loki | `upstream timeout [REDACTED]` |
| 02:13 | Loki | A hostile log line, marked `[UNTRUSTED_LOG_DATA]` |
| 02:14 | Gatus | Media app check: failure, status 503 |

The answer also states that the timeline is not complete, because some sources
give only their current state. The server does not name a root cause.

Run the demo without a homelab:

```bash
git clone https://github.com/ThomasCrouzet/homelab-evidence-mcp.git
cd homelab-evidence-mcp
go run ./demo
```

Then see the [quickstart](quickstart.md) and the
[incident playbook](playbook.md).
