# sunflake-hwlab: the guarded hardware runner for the LUKS lab

`sunflake-hwlab` is the only component allowed to prepare or install to the
lab's spare disks. Kanban workers and other agents ask it for its fixed
operations; they never get raw disk access or reboot permission. A human
records a one-time approval for anything destructive.

It runs on **tower-amd-plain** (the running system, `/dev/sdc`), as root,
built from this repository:

```
nix build .#sunflake-hwlab
sudo ./result/bin/sunflake-hwlab inventory
```

## The three disks

Identity is the **serial** (and WWN), never `/dev/sdX`: the kernel's letters
are assigned in probe order and change between boots. Every run discovers
and prints the mapping first.

| Role | Serial | What it is |
| --- | --- | --- |
| target | `ZFL22EVQ` | Seagate ST2000DM008: the encrypted install target |
| scratch | `PNY061822391501054BE` | PNY CS900 SSD: scratch and the results area |
| system | `1919E18013E5` | the running tower-amd-plain system disk: **never touched** |

The installer USB is never a target. LVMs, dm devices, anything mounted, and
any disk whose serial is unknown are refused.

## Commands

Read-only, change nothing, need no approval:

```
sunflake-hwlab inventory           # every disk by serial, role, mounts, UEFI entries
sunflake-hwlab status              # the lock holder and the recorded runs
sunflake-hwlab run --dry-run --op OP --commit C --iso H
sunflake-hwlab boot-check          # did this boot belong to a recorded run?
```

The operations that change something (each needs a recorded approval):

```
sunflake-hwlab run --op provision-results   # results filesystem on sdb
sunflake-hwlab run --op wipe-target         # destroy sda's contents
sunflake-hwlab run --op install             # wipe + install tower-amd on sda
sunflake-hwlab arm-boot --entry NNNN        # one-shot boot into the test image
```

Exit status: `0` done, `1` a step failed, `2` refused (nothing was changed).

## Approving one operation

An approval is one line, mode 0600, at `/var/lib/sunflake-hwlab/approval`:

```
approve <op> serial=<target serial> commit=<git hash> iso=sha256:<iso hash>
```

A human records it deliberately:

```
sudo sunflake-hwlab approve --op wipe-target --serial ZFL22EVQ \
    --commit "$(git rev-parse --short HEAD)" --iso "sha256:$(sha256sum result/iso/*.iso | cut -d' ' -f1)"
```

It must name the operation, the target serial, the commit and the ISO hash;
an approval for another serial, commit or ISO is refused, and one older than
24 hours expires. One approval authorises **one** operation: it is deleted
when the run finishes, and a dry-run never consumes it.

The destructive format is a wipe of the disk, not a secure erase: the data is
not overwritten.

## One run at a time

A run takes an exclusive lock (`/var/lib/sunflake-hwlab/lock`, an flock, so
the kernel releases it if the process dies). A second run is refused, not
queued, and the refusal names the holder (`lock.holder`). Every run writes a
record to `runs/<run-id>.json`:

- run id, host, test, commit, ISO store path and hash
- every disk by serial (target, scratch, system, installer) and the kernel
  name each had at that moment
- the UEFI entry used and what the next boot depends on
  (`installer-medium`, `oneshot-entry`, `installed-disk`)
- the initrd prompt timing (below)
- each stage with its timestamp

## Surviving a reboot

A hardware run outlives the process that started it, so state that must
survive goes on disk, not in memory:

1. **Results on sdb.** `provision-results` makes a small vfat filesystem
   (label `sunflake-hwlab-results`) on the scratch disk. It is mounted on the
   running system and each run mirrors its record and scanned artifacts there
   under `<run-id>/`. The system disk is never a results location.
2. **Arming the next boot.** `arm-boot --entry NNNN` sets the firmware's
   `BootNext` to an existing entry: the firmware boots it once and then
   returns to `BootOrder`. The entry and the dependency are in the run record.
3. **Returning to the sdc system.** `BootNext` is one-shot, so the boot after
   the test image is the normal order again -- the sdc system. Nothing is
   written to sdc's bootloader for this.
4. **After the reboot**, `sunflake-hwlab boot-check` compares this boot's id
   with the records: it says which run's boot this is, or that it is none.

**What is not automatic.** If the test image hangs (a locked prompt, a kernel
panic before a shell, a firmware menu waiting for a key), nothing brings the
machine back: a human power-cycles it, and the one-shot entry has already
been consumed, so it comes back to the sdc system. The runner does not and
cannot promise recovery from a boot hang.

## The cryptroot prompt

The first version may handle the prompt by hand or over the serial console;
it does not add a keyfile that would bypass the prompt test. The captured
serial transcript is folded into the run record:

```
sudo sunflake-hwlab record-prompt --run <run-id> --device cryptroot \
    --transcript /path/to/console.txt
```

It records when the prompt appeared, how many attempts it took, when it
unlocked or timed out, and whether emergency mode followed -- so a slow
unlock or a hidden prompt is diagnosable. The transcript is kept as an
artifact only if the secret scan finds nothing in it (see below).

## Secrets

The LUKS passphrases are throwaway test fixtures. They live only in the run's
temporary state (`/run/sunflake` on the installer, or a 0600 `<run-id>.secrets`
file under the state dir on the lab machine) and are removed when the run
ends. They are never in argv, the environment, a log or this repository.

Before any artifact is kept or mirrored, it is scanned for: this run's
passphrases verbatim, answers/passphrase/keyfile patterns, PEM private keys,
cryptsetup header dumps, and the binary LUKS header magic. A hit refuses the
whole artifact set -- nothing is kept or copied.

## A first hardware run, in order

1. `inventory`: confirm sda/sdb/sdc by serial, and the USB.
2. `run --dry-run --op wipe-target --commit C --iso H`: read the plan.
3. A human records the approval (above).
4. `run --op wipe-target`: wipes sda only, verified by serial again right
   before the write.
5. Boot the installer image (arm-boot or the USB menu), install tower-amd on
   sda, and answer the cryptroot prompt.
6. Record the prompt transcript and mirror the results to sdb.
7. Reboot from the installed disk's own entry, with no installer medium:
   that is the check that matters.
8. `boot-check`, then read `runs/<run-id>.json` and the results on sdb.
