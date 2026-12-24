# VM tests for the installer ISO: `nix build .#installerTests.smoke`,
# `.#installerTests.luks` and `.#installerTests.e2ePlain`.
#
# They are a top-level output, not `checks`: all of them need KVM, and `nix
# flake check` runs in the sandboxed agent without it. The ISO itself is what
# boots here (`self.installerIso`, through OVMF, from the cdrom), so this is
# the check to run before writing a USB stick. The design is
# plan/sunflake-installer-v3-plan.md ("Tests"); the LUKS lane is
# plan/sunflake-installer-serial-luks-lane.md.
#
#   smoke  boots the ISO, sees the TUI start on tty1, leaves it with Ctrl-C and
#          runs the engine's read-only paths (`hosts`, `run --dry-run`, and a
#          refused pre-flight). Minutes with KVM.
#   luks   the LUKS acceptance lane, serial-first: the same installer build
#          with `console=ttyS0` and no TUI autostart boots straight to a serial
#          shell, the engine installs encrypted `tower-amd` from an answers
#          file, then the installed disk is booted with a wrong cryptroot
#          passphrase and then the right one, checking that the vault never
#          prompts, that /data is absent, that the vault unlocks on demand and
#          closes again, that `user` can log in, and that a second boot behaves
#          the same. Downloads the whole `tower-amd` closure inside the VM.
#   e2ePlain  installs `tower-amd-plain` and reboots with no LUKS prompt, then
#          logs in as the user the first-boot service created.
#
# How the driver talks to the guest. Neither the ISO nor the installed system
# carries the test instrumentation, so there is no `machine.succeed`: the
# driver has the keyboard, the screen (OCR) and the serial port, nothing else.
# The ISO's boot entry puts the kernel console on tty0 only, so:
#
#   - The one thing that needs the screen -- the installer starting by itself
#     on tty1 -- is read with OCR. Not for the word "sunflake": the CD label
#     sunflake-installer is printed in the boot log, and OCR finds it there
#     before the installer exists. The wait is for the network screen's action
#     list, which only the TUI draws.
#   - Everything else goes over ttyS0. The ISO has a root shell on tty2, so the
#     test starts `serial-getty@ttyS0` from there, logs in as root (the ISO's
#     root has an empty password) and runs the engine through a shell whose
#     output can be read exactly.
#   - For the reboot, the test appends `console=ttyS0,115200n8` to the kernel
#     options of the installed boot entries. That is the one edit to the
#     installed system; without it the LUKS prompts and the login would only be
#     on tty0 and the second half would be OCR-bound.
#
# `luks` does none of that: its image (serialInstaller below) has the kernel
# console on ttyS0 from the first line and no TUI autostart, it never reads
# the screen, and it runs the engine from an answers file rather than through
# the TUI. What it proves is LUKS behavior, not the TUI's.
#
# Two things `nix build` does by default that matter here:
#
#   - The build sandbox has no network. QEMU's user networking still gives the
#     guest an address, but nothing answers. `smoke` does not care (`--dry-run`
#     is read-only and makes no request). `luks` and `e2ePlain` cannot work
#     that way: run them with the sandbox off, `nix build
#     .#installerTests.luks --option sandbox false`. They check the network
#     before booting anything and fail at once with a reason, rather than an
#     hour later.
#   - It needs 8 GiB of free RAM for the installing tests, and room for the
#     installed system in the temporary directory: the `tower-amd` closure
#     lands on the blank disk for real.
{
  self,
  inputs,
  ...
}:
let
  system = "x86_64-linux";
  pkgs = inputs.nixpkgs.legacyPackages.${system};
  inherit (pkgs) lib;

  # The tests' answers install `tower-amd` and `tower-amd-plain`; refuse to
  # evaluate at all if the locked sunflake no longer offers those hosts.
  iso =
    assert lib.assertMsg
      (builtins.all (name: builtins.hasAttr name inputs.sunflake.installer.hosts) [
        "tower-amd"
        "tower-amd-plain"
      ])
      "installerTests answer for hosts tower-amd / tower-amd-plain, which the locked sunflake's inputs.sunflake.installer.hosts does not offer";
    self.installerIso;
  isoPath = "${iso}/iso/${iso.isoName}";

  # Derive the expected tower-amd labels from the host table so the test
  # notices if the contract and the installer drift apart.
  towerAmdLabels = inputs.sunflake.installer.hosts.tower-amd.partitionLabels or [ ];
  labelWithSuffix = suffix: lib.findFirst (label: lib.hasSuffix suffix label) "" towerAmdLabels;
  espPartLabel = labelWithSuffix "-esp";
  cryptrootPartLabel = labelWithSuffix "-cryptroot";
  vaultPartLabel = labelWithSuffix "-vault";

  # The serial-first installer image of the LUKS lane: the same installer
  # build (same engine, same payload, same host table), with the kernel
  # console on the serial port from the first line and the full log level,
  # and without the TUI autostart on tty1 -- the lane runs the engine itself,
  # from an answers file, so nothing has to be read off a screen. A test
  # image, not a product.
  #
  # tty0 is not dropped: /dev/console is the last console=, so the ISO's own
  # getty and emergency shell stay on the virtual console, and the serial
  # console is an additional one that systemd's ask-password agent also
  # serves.
  serialInstaller = self.nixosConfigurations.installer.extendModules {
    modules = [
      ({ lib, ... }: {
        boot.kernelParams = lib.mkAfter [
          "console=ttyS0,115200n8"
          "loglevel=7"
        ];
        system.activationScripts.sunflakeInstaller = lib.mkForce "";
      })
    ];
  };
  serialIso = serialInstaller.config.system.build.isoImage;
  serialIsoPath = "${serialIso}/iso/${serialIso.isoName}";

  # Same flags as the test framework's own launcher for x86_64 (nixos/lib/
  # qemu-common.nix): KVM when there is one, TCG otherwise — except `q35`
  # instead of the default `pc` machine: under OVMF+KVM, GRUB's EFI kernel
  # loader hangs reading the kernel from `pc`'s PIIX3 IDE ATAPI `-cdrom`,
  # whereas `q35` attaches `-cdrom` to AHCI SATA and keeps `DISK` as `/dev/vda`.
  qemu = "${pkgs.qemu_test}/bin/qemu-system-x86_64 -machine q35,accel=kvm:tcg -cpu max";

  # QEMU's serial stdio is line-buffered by the test driver. This relay keeps
  # that stream intact and mirrors every byte to a raw file, so the test can
  # wait for prompts that do not end with a newline before typing secrets.
  serialRelay = pkgs.writeScript "qemu-serial-relay" ''
    #!${pkgs.python3}/bin/python3
    ${builtins.readFile ./qemu-serial-relay.py}
  '';

  # The blank target disk, as a sparse qcow2 in the store. The test copies it
  # into its build directory before QEMU writes to it. 256 GiB: the pre-flight
  # needs at least 150 GiB and disko's layout reserves 128 GiB for the vault.
  diskMiB = 256 * 1024;
  blankDisk =
    pkgs.runCommand "sunflake-installer-test-target.qcow2" { nativeBuildInputs = [ pkgs.qemu ]; }
      ''
        qemu-img create -f qcow2 "$out" ${toString diskMiB}M
      '';

  # The answers of plan/sunflake-installer-v3-plan.md. The disk is /dev/vda:
  # the ISO has no disk of its own, so the blank virtio disk is the first one.
  answersFile = "/tmp/answers.json";
  answers = ''
    ( umask 077
    cat > ${answersFile} <<'EOF'
    { "host": "tower-amd", "disk": "/dev/vda", "confirm": "WIPE /dev/vda",
      "luksPassphrases": {"cryptroot": "cryptroot-unlock-a1", "vault": "vault-unlock-b2"},
      "rootPassword": "root-login-c3", "userPassword": "user-login-d4" }
    EOF
    )
  '';
  wrongAnswers = ''
    ( umask 077
    cat > /tmp/answers-wrong.json <<'EOF'
    { "host": "tower-amd", "disk": "/dev/vda", "confirm": "WIPE /dev/vdc",
      "luksPassphrases": {"cryptroot": "cryptroot-unlock-a1", "vault": "vault-unlock-b2"},
      "rootPassword": "root-login-c3", "userPassword": "user-login-d4" }
    EOF
    )
  '';
  plainAnswers = ''
    ( umask 077
    cat > /tmp/answers-plain.json <<'EOF'
    { "host": "tower-amd-plain", "disk": "/dev/vda", "confirm": "WIPE /dev/vda",
      "rootPassword": "root-login-c3", "userPassword": "user-login-d4" }
    EOF
    )
  '';
  # Deliberately unlike anything the log prints: the dry-run check scans the
  # plan for these strings, and a value like "root-pass" would match the
  # legitimate `nixos-install --no-root-passwd` flag. The two LUKS passphrases
  # are the ones the answers above format the headers with; the wrong one is
  # what the LUKS lane types first.
  cryptrootPass = "cryptroot-unlock-a1";
  vaultPass = "vault-unlock-b2";
  rootPass = "root-login-c3";
  userPass = "user-login-d4";
  wrongCryptrootPass = "cryptroot-wrong-zz9";
  secrets = [
    cryptrootPass
    vaultPass
    rootPass
    userPass
    wrongCryptrootPass
  ];

  # Shared by the test scripts: the VMs, and the helpers that read and write
  # the serial console. Markers are split in the typed text (`__B""EGIN__`) so
  # the terminal's echo of a command can never be mistaken for its output.
  prelude = ''
    import os
    import re
    import shutil
    import socket
    import time

    # What follows a newline before a command's first output byte: a terminal
    # emits control sequences when a line is accepted. bash's readline prints
    # "\x1b[?2004l" (bracketed paste off); fish additionally wraps each command
    # in OSC 133 marks ("\x1b]133;C;...\x07"). CSI is "\x1b[" ... letter, OSC is
    # "\x1b]" ... BEL (or ST). Every anchored pattern in this file starts with this.
    ANSI_LEAD = r"(?:(?:\x1b\[[0-9;?]*[a-zA-Z])|(?:\x1b\][^\x07]*(?:\x07|\x1b\\)))*"
    # The same codes can follow output on the same line (fish resets attributes
    # after echoing a command), so an anchored pattern ends with this.
    ANSI_TRAIL = r"(?:\x1b\[[0-9;?]*[a-zA-Z])*"

    WORK = os.environ["NIX_BUILD_TOP"]
    DISK = os.path.join(WORK, "target.qcow2")
    EFI_VARS = os.path.join(WORK, "efi-vars.fd")

    # QEMU cannot write into the store: fresh, writable copies per run.
    shutil.copyfile("${blankDisk}", DISK)
    shutil.copyfile("${pkgs.OVMF.variables}", EFI_VARS)


    # Nix builds set SSL_CERT_FILE=/no-cert-file.crt even with the sandbox off,
    # so an HTTPS request from the builder fails certificate verification even
    # when the network is fine. This preflight only asks whether the builder
    # has a route; the VM checks the real HTTPS cache itself.
    def host_has_network() -> bool:
        try:
            with socket.create_connection(("cache.nixos.org", 443), timeout=20):
                return True
        except OSError:
            return False


    def start_command(
        memory: int,
        cdrom: bool,
        name: str,
        iso: str = "${isoPath}",
        network: bool = True,
    ) -> str:
        raw = os.path.join(WORK, f"serial-{name}.raw")
        args = [
            "${serialRelay}",
            raw,
            "${qemu}",
            "-m", str(memory),
            "-smp", "4",
        ]
        if network:
            args += [
                "-netdev", "user,id=net0",
                "-device", "virtio-net-pci,netdev=net0",
            ]
        else:
            args += ["-nic", "none"]
        args += [
            # OVMF: read-only code, writable variables. nixos-install adds a
            # Boot#### entry, and the second boot finds the disk through it.
            "-drive", "if=pflash,format=raw,unit=0,readonly=on,file=${pkgs.OVMF.firmware}",
            "-drive", "if=pflash,format=raw,unit=1,file=" + EFI_VARS,
            "-drive", "file=" + DISK + ",if=virtio,format=qcow2,cache=writeback,werror=report",
        ]
        if cdrom:
            args += ["-cdrom", iso]
        # exec so the driver's pid is the relay itself, not its shell;
        # machine.release() then sends SIGTERM straight to the relay.
        return "exec " + " ".join(args)


    def start_serial_command(memory: int) -> str:
        """start_command, with the LUKS lane's serial-first installer ISO."""
        return start_command(memory, cdrom=True, name="installer", iso="${serialIsoPath}")


    # systemd colours words inside its console lines ("Starting <green>…"),
    # so a literal pattern cannot be matched against the raw serial log.
    ANSI_RE = re.compile(
        r"\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])"
    )


    def strip_ansi_with_map(text: str) -> tuple[str, list[int]]:
        """Remove terminal escapes, keeping a clean-index -> raw-index map.

        The offset returned by `wait_log` must still index the raw
        `get_console_log()` string used by `sh` and the transcript slices, so
        matching happens on the clean text and the result is mapped back."""
        clean = []
        raw_at = []
        pos = 0
        for esc in ANSI_RE.finditer(text):
            for i in range(pos, esc.start()):
                clean.append(text[i])
                raw_at.append(i)
            pos = esc.end()
        for i in range(pos, len(text)):
            clean.append(text[i])
            raw_at.append(i)
        raw_at.append(len(text))
        return "".join(clean), raw_at


    def console_text(m: QemuMachine) -> str:
        """The serial transcript with terminal escapes removed."""
        return strip_ansi_with_map(m.get_console_log())[0]


    def raw_path(m: QemuMachine) -> str:
        return os.path.join(WORK, f"serial-{m.name}.raw")


    def raw_text(m: QemuMachine) -> str:
        """Everything the VM wrote to its serial port, escapes included.

        The driver's own console log is line-buffered; this raw capture from
        the relay also contains prompts that have no trailing newline.
        """
        try:
            with open(raw_path(m), "rb") as f:
                return f.read().decode("utf-8", "replace")
        except FileNotFoundError:
            return ""


    def raw_clean(m: QemuMachine) -> str:
        return ANSI_RE.sub("", raw_text(m))


    def raw_pos(m: QemuMachine) -> int:
        return len(raw_clean(m))


    def wait_raw(
        m: QemuMachine, pattern: str, start: int = 0, timeout: int = 300
    ) -> int:
        """Wait until `pattern` appears in the decoded raw serial stream after
        clean offset `start`. Returns the clean offset just past the match."""
        deadline = time.monotonic() + timeout
        while True:
            text = raw_clean(m)[start:]
            hit = re.search(pattern, text)
            if hit is not None:
                return start + hit.end()
            if time.monotonic() > deadline:
                raise AssertionError(
                    f"nothing in the raw serial output matched {pattern!r} within {timeout}s. Last output:\n{text[-3000:]}"
                )
            time.sleep(0.2)


    def search_log(
        m: QemuMachine, pattern: str, start: int = 0, timeout: int = 300
    ) -> tuple[re.Match[str], int]:
        """Wait until `pattern` matches the serial log after raw offset `start`.
        Returns the clean-text match and the raw offset just past it."""
        import bisect

        deadline = time.monotonic() + timeout
        while True:
            clean, raw_at = strip_ansi_with_map(m.get_console_log())
            clean_start = bisect.bisect_left(raw_at, start)
            text = clean[clean_start:]
            hit = re.search(pattern, text)
            if hit is not None:
                return hit, raw_at[clean_start + hit.end()]
            if time.monotonic() > deadline:
                raise AssertionError(
                    f"nothing on the serial console matched {pattern!r} within {timeout}s. Last output:\n{text[-3000:]}"
                )
            time.sleep(1)


    def wait_log(m: QemuMachine, pattern: str, start: int = 0, timeout: int = 300) -> int:
        """Wait until `pattern` matches the serial log; returns the offset past it."""
        return search_log(m, pattern, start, timeout)[1]


    def sh(m: QemuMachine, cmd: str, timeout: int = 900) -> tuple[str, int]:
        """Run `cmd` in the shell on ttyS0; return its output and exit status.

        The terminal echoes what is typed, so the output is not read off the
        screen as it appears: `cmd` writes to a file, and the shell prints the
        status and that file after it, between the markers. What comes back is
        the program's output and nothing else.

        The shell on ttyS0 is not always bash: after `login` it is the user's,
        fish. So the typed lines are plain commands every shell understands,
        and `cmd` itself (bash syntax: `{ ...; }`, `$?`, `[[ ]]`) is carried
        base64-encoded in a file and run by bash.

        The output and the marker come from one command line, with a bare
        `echo` between them so the marker starts a line even when the output
        does not end with one. Two command lines would put a prompt between
        them, and a prompt carries escape sequences; bash's readline also
        prints its own at the start of a command's first output line, which
        is why every anchored pattern here starts with ANSI_LEAD."""
        import base64

        start = len(m.get_console_log())
        # Per-UID scratch names: the same shell session is used as `user` and
        # then as `root`, and protected_regular stops root overwriting files
        # owned by user in sticky /tmp.
        tmp = "/tmp/sunflake-test-$(id -u)"
        script = cmd + f'\necho "RC=$?" > {tmp}.rc\n'
        encoded = base64.b64encode(script.encode()).decode()
        lines = (
            ['echo __B""EGIN__']
            + ['printf %s ' + encoded[i:i + 76] + ' ' + ('>' if i == 0 else '>>') + f' {tmp}.b64' for i in range(0, len(encoded), 76)]
            + [
                f"base64 -d {tmp}.b64 > {tmp}.sh",
                f"bash {tmp}.sh </dev/null > {tmp}.out 2>&1",
                # `command cat` bypasses user aliases: the Home Manager shell
                # config aliases `cat` to `bat`, whose boxed output is not raw.
                f'command cat {tmp}.rc {tmp}.out; echo; echo __E""ND__',
            ]
        )
        for line in lines:
            m.send_console(line + "\n")
            time.sleep(0.2)
        end = wait_log(m, r"(?m)^" + ANSI_LEAD + r"__END__" + ANSI_TRAIL + r"$", start, timeout)
        text = m.get_console_log()[start:end]
        text = text[text.rindex("__BEGIN__"):]
        # The marker follows the output on its own line; it is not output.
        text = text[: text.rindex("__END__")]
        # The status line, then the output. The echoed lines above the status
        # show "RC=$?", never a number.
        hit = re.search(r"(?m)^" + ANSI_LEAD + r"RC=(\d+)\n(.*)\Z", text, re.S)
        if hit is None:
            raise AssertionError(f"could not find the command's status in:\n{text}")
        # The bare `echo` before the marker guarantees the marker starts a
        # line even when the command's output does not end with one; its
        # newline is the last character captured and is not output.
        return hit.group(2)[:-1], int(hit.group(1))


    def login(m: QemuMachine, user: str) -> None:
        """Wait for the installer ISO's serial autologin root shell."""
        wait_raw(m, r"login: root \(automatic login\)", 0, 120)
        wait_raw(m, r"root@nixos", 0, 120)
        start = len(m.get_console_log())
        m.send_console('echo __LO""GIN__$(id -un)\n')
        wait_log(
            m,
            r"(?m)^" + ANSI_LEAD + r"__LOGIN__" + re.escape(user) + ANSI_TRAIL + r"$",
            start,
            60,
        )


    def login_prompt(m: QemuMachine, user: str, password: str) -> None:
        """Log in at the installed system's serial login prompt.

        Wait for the raw `login: ` prompt before the username and for the raw
        `Password: ` prompt (which login prints after disabling echo) before
        the password. The raw stream is not line-buffered, so neither step
        depends on a fixed pause.
        """
        pos = wait_raw(m, r"login: ", 0, 300)
        m.send_console(user + "\n")
        pos = wait_raw(m, r"Password: ", pos, 120)
        start = len(m.get_console_log())
        m.send_console(password + "\n")
        # The shell prompt is not a fixed string: when the staged base desktop
        # Home Manager profile is active, Starship replaces fish's default
        # prompt (showing just `~` for the home directory). Wait for fish's
        # welcome banner or the unprefixed prompt; tty input queues while the
        # shell finishes its startup files.
        wait_raw(m, r"Welcome to fish|user@tower-amd(?:-plain)? ~", pos, 120)
        m.send_console('echo __LO""GIN__$(id -un)\n')
        wait_log(
            m,
            r"(?m)^" + ANSI_LEAD + r"__LOGIN__" + re.escape(user) + ANSI_TRAIL + r"$",
            start,
            90,
        )


    def unlock(m: QemuMachine, passphrases: list[tuple[str, str]]) -> int:
        """Answer the LUKS prompts of the installed system; returns the log offset.

        Each prompt is awaited in the raw serial stream before its passphrase
        is typed, so no fixed pause is involved. The prompt may be split by
        terminal colour codes around other text; the passphrase phrase itself
        is plain."""
        greeting = r"Welcome to NixOS.*ttyS0"
        pos = 0
        for name, secret in passphrases:
            pos = wait_raw(m, rf"Cryptography Setup for {re.escape(name)}", pos, 900)
            pos = wait_raw(
                m, rf"Please enter passphrase for disk .*\({re.escape(name)}\)", pos, 300
            )
            m.send_console(secret + "\n")
        return wait_log(m, greeting, 0, 900)


    def unlock_cryptroot(
        m: QemuMachine, wrong: str, right: str, timeout: int = 900
    ) -> None:
        """Boot the installed disk through cryptroot, wrong passphrase first.

        The raw serial stream exposes the prompt text (the driver's console
        log is line-buffered). Wait for the first prompt, type the wrong
        passphrase, then wait for the retry prompt and confirm the unlock did
        not finish; type the right passphrase and wait for the unlock and the
        login banner. The log must hold the prompt exactly twice and the
        unlock-finished line exactly once.

        `vault` must never be asked for; the caller asserts that over the
        whole log."""
        prompt = r"Please enter passphrase for disk " + re.escape(CRYPTROOT_LABEL)
        finished = r"Finished Cryptography Setup for cryptroot"
        pos = wait_raw(m, r"Cryptography Setup for cryptroot", 0, timeout)
        pos = wait_raw(m, prompt, pos, 120)
        m.send_console(wrong + "\n")
        # The retry prompt appears only after the wrong passphrase was read
        # and rejected (its KDF pass included).
        pos = wait_raw(m, prompt, pos, 120)
        assert raw_clean(m).count(finished) == 0, (
            "the wrong cryptroot passphrase unlocked the disk"
        )
        m.send_console(right + "\n")
        wait_log(m, finished, 0, timeout)
        wait_log(m, r"Welcome to NixOS.*ttyS0", 0, timeout)
        transcript = console_text(m)
        prompts = len(re.findall(prompt, transcript))
        assert prompts == 2, (
            f"expected the cryptroot prompt twice (the wrong passphrase refused, then asked again), saw {prompts}"
        )
        assert len(re.findall(finished, transcript)) == 1, (
            "the cryptroot unlock finished more than once"
        )


    def wait_screen(m: QemuMachine, pattern: str, timeout: int = 900) -> str:
        """Wait until raw OCR on `m.get_screen_text()` matches `pattern`.

        `wait_for_text` runs `get_screen_text_variants()`, which upscales
        1280x800/1920x1200 OVMF framebuffers ~4x with ImageMagick `-blur 1x65535`
        and can spend tens of minutes on a single GRUB splash frame."""
        deadline = time.monotonic() + timeout
        last = ""
        while True:
            last = m.get_screen_text()
            if re.search(pattern, last) is not None:
                return last
            if time.monotonic() > deadline:
                m.screenshot("wait-screen-timeout")
                raise AssertionError(
                    f"nothing on screen matched {pattern!r} within {timeout}s. Last OCR:\n{last}"
                )
            time.sleep(1)


    def wait_vt(m: QemuMachine, vt: int, pattern: str, timeout: int = 120) -> None:
        """Switch to virtual terminal `vt` and wait for its screen to match.

        A VT switch is asynchronous: logind notices it and starts the getty,
        and keys sent before that reach the terminal that still has the
        keyboard. Waiting for a string that only that VT shows (its login
        banner) is what makes typing afterwards land where it is meant to."""
        m.send_key(f"ctrl-alt-f{vt}")
        wait_screen(m, pattern, timeout)


    def boot_iso() -> QemuMachine:
        """Boot the installer ISO, leave the TUI, and open a root shell on ttyS0."""
        machine = create_machine(start_command(memory=MEMORY, cdrom=True, name="installer"), name="installer")
        machine.start()

        with subtest("the installer starts by itself on tty1"):
            # The network screen's body: the boot log also says "sunflake"
            # (the CD label), the TUI alone says this. Not the action list:
            # the box's dim-green text is what OCR mangles.
            wait_screen(machine, r"(?i)downloads the system from", timeout=900)
            machine.screenshot("installer-tty1")

        with subtest("a serial console for the rest of the test"):
            # tty2 is a root shell with no TUI on it (nix/iso.nix).
            # logind starts its getty when the switch is seen, so the banner
            # comes before the shell; wait for the banner before typing.
            wait_vt(machine, 2, r"(?i)nixos login:")
            failure = None
            for _ in range(3):
                start = len(machine.get_console_log())
                machine.send_chars("systemctl start serial-getty@ttyS0\n", delay=0.03)
                try:
                    wait_log(machine, r"Welcome to NixOS", start, 60)
                    break
                except AssertionError as e:
                    failure = e
                    time.sleep(5)
            else:
                machine.screenshot("installer-tty2")
                raise AssertionError(
                    "the serial getty did not start; see installer-tty1.png and installer-tty2.png"
                ) from failure
            login(machine, "root")
            out, rc = sh(machine, "id -un")
            assert rc == 0 and out.strip() == "root", f"not a root shell on ttyS0: {out!r}"

        with subtest("the TUI owns tty1 until Ctrl-C"):
            tui = "pgrep -f 'bin/sunflake-install$'"
            out, rc = sh(machine, tui)
            assert rc == 0, f"the TUI is not running on tty1: {out!r}"

            # Back to the TUI, and wait until its screen is the one showing:
            # Ctrl-C sent while another VT has the keyboard would leave it
            # running on tty1.
            wait_vt(machine, 1, r"(?i)downloads the system from")
            machine.send_key("ctrl-c")
            out, rc = sh(machine, f"( for i in $(seq 60); do {tui} >/dev/null || exit 0; sleep 1; done; exit 1 )")
            assert rc == 0, "the TUI did not exit on Ctrl-C"

            # Ctrl-C leaves a root shell on the same tty (nix/iso.nix).
            machine.send_chars("echo SHELL-$(id -un)-$(fgconsole)\n", delay=0.03)
            wait_screen(machine, r"SHELL.root", timeout=120)

        return machine


    def boot_serial_iso() -> QemuMachine:
        """Boot the LUKS lane's serial-first installer and open a root shell on ttyS0.

        No screen and no OCR: the kernel console is ttyS0 from the start, the
        serial getty comes up with multi-user.target, and the TUI does not
        start by itself, so the shell on the serial console is all there is.
        """
        machine = create_machine(start_serial_command(memory=MEMORY), name="installer")
        machine.start()
        with subtest("the kernel logs to the serial console from the start"):
            # Before any userspace: the kernel's own lines on ttyS0.
            wait_log(machine, r"Linux version \d", timeout=900)
        with subtest("a root shell on the serial console"):
            wait_log(machine, r"Welcome to NixOS", timeout=900)
            login(machine, "root")
            out, rc = sh(machine, "id -un")
            assert rc == 0 and out.strip() == "root", f"not a root shell on ttyS0: {out!r}"
        with subtest("the TUI did not start by itself"):
            out, rc = sh(machine, "pgrep -f 'bin/sunflake-install$' || true")
            assert out.strip() == "", f"the TUI is running on the serial-first image: {out!r}"
        return machine


    def append_serial_console(m: QemuMachine) -> None:
        """Put the installed kernel's console on ttyS0, appended last.

        Appended, not prepended: when several console= are given, the last
        one is /dev/console, and systemd's passphrase prompt goes there.
        """
        sh(
            m,
            "for f in /mnt/boot/loader/entries/*.conf; do\n"
            + "  if grep -q '^options ' \"$f\"; then sed -i 's/^options \\(.*\\)$/options \\1 console=ttyS0,115200n8/' \"$f\";\n"
            + "  else echo 'options console=ttyS0,115200n8' >> \"$f\"; fi\ndone",
        )
        sh(m, "sync")
  '';

  # The LUKS lane (plan/sunflake-installer-serial-luks-lane.md): install
  # encrypted tower-amd from the serial-first image, then boot the installed
  # disk and check the boot prompt, the vault, the first-boot login and a
  # second boot.
  luksLane = ''
    with subtest("the engine installs encrypted tower-amd onto the blank disk"):
        sh(machine, LUKS_ANSWERS)
        out, rc = sh(machine, "stat -c %a /tmp/answers.json")
        assert rc == 0 and out.strip() == "600", f"the answers file is not 0600: {out!r}"
        out, rc = sh(machine, "sunflake-install run --answers /tmp/answers.json", timeout=4 * 60 * 60)
        print(out)
        assert rc == 0, f"the install exited {rc}"
        leaked = [s for s in SECRETS if s in out]
        assert leaked == [], f"the install log printed secrets: {leaked}"

    with subtest("the target has both LUKS headers and disko mounted every mount point"):
        out, rc = sh(machine, "test -e /mnt/var/lib/sunflake/initial-passwords")
        assert rc == 0, "the password hashes are missing from /mnt"
        out, rc = sh(machine, "grep -c -E '^(root|user):[$]6[$]' /mnt/var/lib/sunflake/initial-passwords")
        assert rc == 0 and out.strip() == "2", f"expected a SHA-512 hash each for root and user:\n{out}"
        # disko mounted both LUKS devices during the install, the vault too.
        out, rc = sh(machine, "mountpoint -q /mnt/data && echo mounted")
        assert rc == 0 and "mounted" in out, f"/mnt/data was not mounted by disko:\n{out}"
        out, rc = sh(machine, "cryptsetup status vault")
        assert rc == 0 and "type:    LUKS2" in out, f"the vault is not an open LUKS2 device:\n{out}"
        out, rc = sh(machine, "cryptsetup status cryptroot")
        assert rc == 0 and "type:    LUKS2" in out, f"cryptroot is not an open LUKS2 device:\n{out}"

    with subtest("the installed system pins its boot and vault devices to this host's partition labels"):
        out, rc = sh(machine, "lsblk -no PARTLABEL /dev/vda1")
        assert rc == 0 and out.strip() == ESP_LABEL, (
            f"the target ESP has the wrong partition label:\n{out}"
        )
        # Read the target's files inside a chroot: /mnt/etc/fstab is an
        # absolute symlink to /etc/static/fstab, which from the live ISO would
        # resolve to the ISO's /etc instead of the target's.
        # Use the target profile's grep by absolute path: the live ISO's PATH
        # points at store paths that do not exist inside the chroot.
        out, rc = sh(
            machine,
            f"chroot /mnt /bin/sh -c \"/nix/var/nix/profiles/system/sw/bin/grep -q '/dev/disk/by-partlabel/{ESP_LABEL}' /etc/fstab && "
            f"/nix/var/nix/profiles/system/sw/bin/grep -q '/dev/disk/by-partlabel/{VAULT_LABEL}' /etc/crypttab && echo pinned\"",
        )
        assert rc == 0 and "pinned" in out, f"fstab/crypttab do not use this host's partition labels:\n{out}"

    with subtest("the target store holds the prebuilt Home Manager generation"):
        out, rc = sh(machine, "cat /mnt/var/lib/sunflake/home-activation")
        assert rc == 0, f"the home activation marker is missing:\n{out}"
        homeGen = out.strip()
        assert homeGen.startswith("/nix/store/") and homeGen.endswith("-home-manager-generation"), (
            f"unexpected home generation path in the marker: {homeGen!r}"
        )
        out, rc = sh(machine, f"test -x '/mnt{homeGen}/activate' && echo staged")
        assert rc == 0 and "staged" in out, f"the generation's activate script is not in the target store:\n{out}"
        out, rc = sh(machine, "test -L /mnt/nix/var/nix/gcroots/sunflake-home-activation && readlink /mnt/nix/var/nix/gcroots/sunflake-home-activation")
        assert rc == 0 and out.strip() == homeGen, (
            f"the target store's GC root does not point at {homeGen!r}:\n{out}"
        )
        out, rc = sh(machine, "stat -c %a /mnt/var/lib/sunflake/home-activation")
        assert rc == 0 and out.strip() == "600", f"the home activation marker is not 0600:\n{out}"

    append_serial_console(machine)
    machine.send_console("poweroff\n")
    machine.wait_for_shutdown()

    target = create_machine(
        start_command(memory=MEMORY, cdrom=False, name="target", network=False), name="target"
    )
    target.start()

    with subtest("first boot: a wrong cryptroot passphrase is refused, then the right one boots"):
        unlock_cryptroot(target, WRONG_CRYPTROOT, CRYPTROOT)
        transcript = console_text(target)
        assert "Cryptography Setup for vault" not in transcript, "the vault was asked for at boot"
        assert VAULT_LABEL not in transcript, "the vault was asked for at boot"

    with subtest("/data is absent after boot: the vault stayed closed"):
        login_prompt(target, "user", USER_PASS)
        out, rc = sh(target, "id -un")
        assert rc == 0 and out.strip() == "user", f"id -un printed {out!r}"
        out, rc = sh(target, "hostname")
        assert rc == 0 and out.strip() == "tower-amd", f"hostname printed {out!r}"
        out, rc = sh(target, "findmnt -n /data || echo absent")
        assert "absent" in out, f"/data is mounted:\n{out}"
        out, rc = sh(target, "test -e /dev/mapper/vault && echo open || echo closed")
        assert "closed" in out, f"the vault is open after boot:\n{out}"
        out, rc = sh(target, "test ! -e /var/lib/sunflake/initial-passwords")
        assert rc == 0, "the first-boot service left the password hashes behind"

    with subtest("first boot activated the staged home environment offline"):
        out, rc = sh(target, "systemctl is-active sunflake-firstboot-home.service")
        assert rc == 0 and out.strip() == "active", f"first-boot home service is not active:\n{out}"
        out, rc = sh(target, "test ! -e /var/lib/sunflake/home-activation")
        assert rc == 0, "the first-boot home activation left its marker behind"
        out, rc = sh(target, "readlink -f ~/.local/state/nix/profiles/home-manager")
        assert rc == 0 and out.strip() == homeGen, (
            f"the home-manager profile points at {out.strip()!r}, want {homeGen!r}"
        )
        out, rc = sh(target, "readlink -f ~/.local/state/home-manager/gcroots/current-home")
        assert rc == 0 and out.strip() == homeGen, (
            f"the home-manager current-home GC root points at {out.strip()!r}, want {homeGen!r}"
        )
        out, rc = sh(
            target,
            "test -L ~/.config/hypr/hyprland.lua && test -L ~/.config/caelestia/shell.json && "
            "test -L ~/.config/systemd/user/caelestia.service && "
            "test -L ~/.config/environment.d/10-home-manager.conf && "
            "test -L ~/.local/share/applications/org.quickshell.desktop && echo linked",
        )
        assert rc == 0 and "linked" in out, f"the home files were not linked:\n{out}"
        out, rc = sh(target, "stat -c %U:%G ~/.local/state/nix/profiles")
        assert rc == 0 and out.strip() == "user:users", (
            f"the home profiles directory is not owned by user:users:\n{out}"
        )
        # The installer stages the base desktop profile, not the full app and
        # agent suite. The desktop commands are on the profile PATH; full-only
        # ones are absent until `rebuild home` switches to user@<host>.
        profile_bin = "~/.nix-profile/bin"
        out, rc = sh(
            target,
            f"test -x {profile_bin}/caelestia && test -x {profile_bin}/ghostty && "
            f"test ! -e {profile_bin}/hermes && test ! -e {profile_bin}/zen-beta && echo base-desktop",
        )
        assert rc == 0 and "base-desktop" in out, (
            f"the staged profile is not the base desktop profile:\n{out}"
        )

    # The documented sequence (sunflake modules/system/storage):
    #   sudo systemctl start systemd-cryptsetup@vault.service && sudo mount /data
    # The unit is generated from /etc/crypttab, which the installed system may
    # not have; if it is missing or broken, that is the sunflake card
    # t_42a2dbda's scope, not something to work around in the installer. The
    # failure is recorded here and re-raised at the end, so the reboot and
    # login evidence is still collected in the same run.
    vaultFailure = None
    with subtest("the vault unlocks on demand and /data mounts, then closes again"):
        out, rc = sh(target, "systemctl cat systemd-cryptsetup@vault.service")
        print(out)
        if rc != 0:
            vaultFailure = AssertionError(
                "there is no systemd-cryptsetup@vault.service after boot, so the documented "
                "`systemctl start systemd-cryptsetup@vault.service` cannot work (sunflake t_42a2dbda):\n" + out
            )
            print("VAULT ON DEMAND FAILED:", vaultFailure)
        else:
            try:
                # Type the documented unlock-and-mount line as one command, to
                # the interactive shell. `sudo -k` makes the sudo password
                # prompt certain; the first sudo then gets the user password
                # and the service asks for the vault's passphrase. The second
                # sudo (mount) reuses that fresh timestamp, so the prompts
                # cannot get out of step with a sh() helper's piped input.
                start = len(target.get_console_log())
                raw_start = raw_pos(target)
                target.send_console(
                    'sudo -k; sudo systemctl start systemd-cryptsetup@vault.service && sudo mount /data; echo __VAULT""_OPEN_DONE__\n'
                )
                pos = wait_raw(target, r"\[sudo\] password for user: ", raw_start, 120)
                target.send_console(USER_PASS + "\n")
                # The lock emoji is part of the console prompt only; the wall
                # notice also quotes the prompt text without it.
                pos = wait_raw(
                    target,
                    "🔐 Please enter passphrase for disk " + re.escape(VAULT_LABEL) + r" \(vault\) on /data:",
                    pos,
                    300,
                )
                target.send_console(VAULT + "\n")
                wait_log(
                    target,
                    r"(?m)^" + ANSI_LEAD + r"__VAULT_OPEN_DONE__" + ANSI_TRAIL + r"$",
                    start,
                    300,
                )
                transcript = target.get_console_log()[start:]

                out, rc = sh(target, "test -e /dev/mapper/vault && echo open || echo closed")
                assert "open" in out, f"the vault did not open:\n{out}\n{transcript}"
                out, rc = sh(target, "mountpoint -q /data && echo mounted")
                assert rc == 0 and "mounted" in out, f"/data did not mount:\n{out}"
                # sudo's timestamp is still valid: no password prompt here.
                # -n makes a surprise prompt fail at once instead of hanging.
                out, rc = sh(target, "sudo -n sh -c 'echo lane > /data/lane-marker' && cat /data/lane-marker")
                assert rc == 0 and "lane" in out, f"could not write and read /data:\n{out}"

                # The documented close line, again as one interactive command.
                start = len(target.get_console_log())
                raw_start = raw_pos(target)
                target.send_console(
                    'sudo -k; sudo umount /data && sudo systemctl stop systemd-cryptsetup@vault.service; echo __VAULT""_CLOSE_DONE__\n'
                )
                wait_raw(target, r"\[sudo\] password for user: ", raw_start, 120)
                target.send_console(USER_PASS + "\n")
                wait_log(
                    target,
                    r"(?m)^" + ANSI_LEAD + r"__VAULT_CLOSE_DONE__" + ANSI_TRAIL + r"$",
                    start,
                    300,
                )
                transcript = target.get_console_log()[start:]

                out, rc = sh(target, "findmnt -n /data || echo unmounted; test -e /dev/mapper/vault && echo open || echo closed")
                assert "unmounted" in out and "closed" in out, f"the vault did not close again:\n{out}\n{transcript}"
            except AssertionError as e:
                vaultFailure = e
                print("VAULT ON DEMAND FAILED:", e)

    with subtest("second boot: the same single prompt and the same vault behavior"):
        target.send_monitor_command("system_powerdown")
        target.wait_for_shutdown()
        second = create_machine(
            start_command(memory=MEMORY, cdrom=False, name="target2", network=False),
            name="target2",
        )
        second.start()
        unlock_cryptroot(second, WRONG_CRYPTROOT, CRYPTROOT)
        transcript = console_text(second)
        assert "Cryptography Setup for vault" not in transcript, "the vault was asked for on the second boot"
        login_prompt(second, "user", USER_PASS)
        out, rc = sh(second, "findmnt -n /data || echo absent")
        assert "absent" in out, f"/data is mounted on the second boot:\n{out}"
        out, rc = sh(second, "systemctl is-active sunflake-firstboot-home.service")
        assert rc == 0 and out.strip() == "active", f"the home service is not a successful no-op on the second boot:\n{out}"
        out, rc = sh(second, "test ! -e /var/lib/sunflake/home-activation")
        assert rc == 0, "the second boot did not leave the marker removed"
        out, rc = sh(second, "readlink -f ~/.local/state/nix/profiles/home-manager")
        assert rc == 0 and out.strip() == homeGen, (
            f"the second boot changed the home profile to {out.strip()!r}"
        )

        # Stage a broken marker as root for the next boot, to prove a failed
        # first-boot activation is surfaced and does not fall through to SDDM.
        pos = raw_pos(second)
        second.send_console("exit\n")
        pos = wait_raw(second, r"login: ", pos, 120)
        second.send_console("root\n")
        pos = wait_raw(second, r"Password: ", pos, 120)
        second.send_console(ROOT_PASS + "\n")
        wait_raw(second, r"root@tower-amd(?:-plain)? ~", pos, 120)
        out, rc = sh(
            second,
            "printf '%s\\n' /nix/store/missing-home-manager-generation "
            "> /var/lib/sunflake/home-activation && id -un",
        )
        assert rc == 0 and out.strip() == "root", f"could not stage the failure marker as root:\n{out}"
        second.send_monitor_command("system_powerdown")
        second.wait_for_shutdown()

    third = create_machine(
        start_command(memory=MEMORY, cdrom=False, name="target3", network=False),
        name="target3",
    )
    third.start()
    unlock(third, [("cryptroot", CRYPTROOT)])
    with subtest("a failed home activation is surfaced and blocks the display manager"):
        wait_raw(third, r"first-boot home activation failed", 0, 300)
        login_prompt(third, "user", USER_PASS)
        out, rc = sh(third, "systemctl is-failed sunflake-firstboot-home.service")
        assert rc == 0 and "failed" in out, f"the home service did not fail on the broken marker:\n{out}"
        out, rc = sh(third, "systemctl show -p ActiveState --value display-manager.service")
        assert out.strip() not in ("active", "activating", "reloading"), (
            f"display-manager started despite the failed home activation:\n{out}"
        )
        # /var/lib/sunflake is 0700 root, so inspect the kept marker and log as
        # root after confirming the user session and systemd state above.
        pos = raw_pos(third)
        third.send_console("exit\n")
        pos = wait_raw(third, r"login: ", pos, 120)
        third.send_console("root\n")
        pos = wait_raw(third, r"Password: ", pos, 120)
        third.send_console(ROOT_PASS + "\n")
        wait_raw(third, r"root@tower-amd(?:-plain)? ~", pos, 120)
        out, rc = sh(
            third,
            "test -e /var/lib/sunflake/home-activation && "
            "test -s /var/lib/sunflake/home-activation.log && "
            "grep -q 'no activate script' /var/lib/sunflake/home-activation.log && echo kept",
        )
        assert rc == 0 and "kept" in out, f"the failure did not keep the marker and log:\n{out}"
    third.send_monitor_command("system_powerdown")
    third.wait_for_shutdown()

    with subtest("no secret was ever printed"):
        # The whole serial transcript of every boot in this run, the install
        # log included (it is on the serial console too).
        logs = "".join(m.get_console_log() for m in (machine, target, second, third))
        logs += "".join(raw_text(m) for m in (machine, target, second, third))
        leaked = [s for s in SECRETS if s in logs]
        assert leaked == [], f"a secret appeared in the serial log: {leaked}"

    if vaultFailure is not None:
        raise vaultFailure
  '';

  # A test: the prelude, the fixture values, the script. `ocr` is only for the
  # tests that read a screen (smoke, e2ePlain); the LUKS lane never does.
  mkTest =
    {
      name,
      timeout,
      memory,
      script,
      ocr ? true,
    }:
    pkgs.testers.runNixOSTest {
      name = "sunflake-installer-${name}";
      nodes = { };
      enableOCR = ocr;
      globalTimeout = timeout;
      # There is no node, so the framework does not ask for KVM by default.
      requiredFeatures.kvm = true;
      testScript =
        prelude
        + "\n\n\n"
        + ''
          MEMORY = ${toString memory}
          ANSWERS = ${builtins.toJSON answers}
          WRONG_ANSWERS = ${builtins.toJSON wrongAnswers}
          PLAIN_ANSWERS = ${builtins.toJSON plainAnswers}
          LUKS_ANSWERS = ${builtins.toJSON answers}
          CRYPTROOT = ${builtins.toJSON cryptrootPass}
          VAULT = ${builtins.toJSON vaultPass}
          ESP_LABEL = ${builtins.toJSON espPartLabel}
          CRYPTROOT_LABEL = ${builtins.toJSON cryptrootPartLabel}
          VAULT_LABEL = ${builtins.toJSON vaultPartLabel}
          ROOT_PASS = ${builtins.toJSON rootPass}
          USER_PASS = ${builtins.toJSON userPass}
          WRONG_CRYPTROOT = ${builtins.toJSON wrongCryptrootPass}
          SECRETS = ${builtins.toJSON secrets}
        ''
        + script;
    };
in
{
  installerTests = {
    smoke = mkTest {
      name = "smoke";
      timeout = 2 * 60 * 60;
      memory = 2048;
      script = ''
        print("cache.nixos.org reachable from the builder:", host_has_network())
        print("(not needed here: --dry-run makes no network request)")

        machine = boot_iso()

        with subtest("the disko wrapper is staged on the ISO"):
            # The engine imports /iso/installer/disko-wrapper.nix (src/internal/
            # engine DefaultPaths); a real install fails if the ISO content entry
            # ever stops staging it. Existence only: its shape is what
            # nix/checks/host-contract.nix asserts for every host.
            out, rc = sh(machine, "test -f /iso/installer/disko-wrapper.nix")
            assert rc == 0, f"/iso/installer/disko-wrapper.nix is not on the ISO:\n{out}"

        with subtest("the host table is JSON and offers tower-amd"):
            out, rc = sh(machine, "sunflake-install hosts")
            assert rc == 0, f"sunflake-install hosts exited {rc}:\n{out}"
            assert '"tower-amd"' in out, f"no tower-amd in the host table:\n{out}"
            assert '"tower-amd-plain"' in out, f"no tower-amd-plain in the host table:\n{out}"
            assert (
                '"partitionLabels":["sunflake-tower-amd-cryptroot","sunflake-tower-amd-esp","sunflake-tower-amd-vault"]'
                in out
            ), f"the tower-amd partition labels are not in the host table:\n{out}"
            assert (
                '"partitionLabels":["sunflake-tower-amd-plain-esp","sunflake-tower-amd-plain-root"]'
                in out
            ), f"the tower-amd-plain partition labels are not in the host table:\n{out}"

        with subtest("--dry-run prints the plan and exits 0"):
            sh(machine, ANSWERS)

            out, rc = sh(machine, "sunflake-install run --answers ${answersFile} --dry-run")
            assert rc == 0, f"--dry-run exited {rc}:\n{out}"
            assert "disko" in out, f"the plan does not mention disko:\n{out}"
            assert "nixos-install" in out, f"the plan does not mention nixos-install:\n{out}"
            assert 'homeConfigurations."user@tower-amd-desktop".activationPackage' in out, (
                f"the plan does not build the base desktop Home Manager generation:\n{out}"
            )
            leaked = [s for s in SECRETS if s in out]
            assert leaked == [], f"--dry-run printed secrets: {leaked}"

        with subtest("the unencrypted host plans without LUKS or /mnt/data"):
            sh(machine, PLAIN_ANSWERS)
            out, rc = sh(machine, "sunflake-install run --answers /tmp/answers-plain.json --dry-run")
            assert rc == 0, f"plain --dry-run exited {rc}:\n{out}"
            assert "mountpoint -q /mnt/agents" in out, f"the plain plan is missing /mnt/agents:\n{out}"
            assert 'homeConfigurations."user@tower-amd-plain-desktop".activationPackage' in out, (
                f"the plain plan does not build its base desktop Home Manager generation:\n{out}"
            )
            for bad in ("cryptroot", "vault", "/mnt/data", "/run/sunflake/luks-"):
                assert bad not in out, f"the plain plan mentions {bad!r}:\n{out}"

        with subtest("a wrong confirm is refused before anything is touched"):
            sh(machine, WRONG_ANSWERS)
            out, rc = sh(machine, "sunflake-install run --answers /tmp/answers-wrong.json --dry-run")
            assert rc == 2, f"a wrong confirm exited {rc}, expected 2:\n{out}"

        machine.send_console("poweroff\n")
        machine.wait_for_shutdown()
      '';
    };

    # The LUKS acceptance lane (plan/sunflake-installer-serial-luks-lane.md):
    # serial-first, answers-file install of the real tower-amd closure, then
    # the installed system's boot, vault and login behavior.
    luks = mkTest {
      name = "luks";
      timeout = 8 * 60 * 60;
      memory = 8192;
      ocr = false;
      script = ''
        if not host_has_network():
            raise RuntimeError(
                "the builder has no network, so the VM cannot reach cache.nixos.org. "
                "This test downloads the tower-amd closure inside the VM: build it with "
                "`nix build .#installerTests.luks --option sandbox false`."
            )

        machine = boot_serial_iso()
        out, rc = sh(machine, "timeout 30 bash -c 'exec 3<>/dev/tcp/cache.nixos.org/443' && echo reachable")
        assert rc == 0 and "reachable" in out, f"cache.nixos.org is not reachable from the VM:\n{out}"

        ${luksLane}
      '';
    };

    e2ePlain = mkTest {
      name = "e2e-plain";
      timeout = 8 * 60 * 60;
      memory = 8192;
      script = ''
        if not host_has_network():
            raise RuntimeError(
                "the builder has no network, so the VM cannot reach cache.nixos.org. "
                "This test downloads the tower-amd-plain closure inside the VM: build it with "
                "`nix build .#installerTests.e2ePlain --option sandbox false`."
            )

        machine = boot_iso()

        with subtest("the VM can reach cache.nixos.org"):
            out, rc = sh(
                machine,
                "command -v nmcli >/dev/null && nmcli networking on; "
                + "( for i in $(seq 60); do ip -4 route show default | grep -q . && exit 0; sleep 2; done; exit 1 )",
            )
            assert rc == 0, f"the VM never got a default route:\n{out}"
            out, rc = sh(machine, "timeout 30 bash -c 'exec 3<>/dev/tcp/cache.nixos.org/443' && echo reachable")
            assert rc == 0 and "reachable" in out, f"cache.nixos.org is not reachable from the VM:\n{out}"

        with subtest("the engine installs tower-amd-plain onto the blank disk"):
            sh(machine, PLAIN_ANSWERS)
            out, rc = sh(machine, "sunflake-install run --answers /tmp/answers-plain.json", timeout=4 * 60 * 60)
            print(out)
            assert rc == 0, f"the install exited {rc}"
            leaked = [s for s in SECRETS if s in out]
            assert leaked == [], f"the install log printed secrets: {leaked}"

        with subtest("the target holds what the engine steps promise"):
            out, rc = sh(machine, "test -e /mnt/var/lib/sunflake/initial-passwords")
            assert rc == 0, "the password hashes are missing from /mnt"
            out, rc = sh(machine, "grep -c -E '^(root|user):[$]6[$]' /mnt/var/lib/sunflake/initial-passwords")
            assert rc == 0 and out.strip() == "2", f"expected a SHA-512 hash each for root and user:\n{out}"
            out, rc = sh(machine, "test -e /mnt/home/user/Projects/sunflake/flake.nix")
            assert rc == 0, "the repository was not copied to /home/user/Projects/sunflake"
            out, rc = sh(
                machine,
                "! grep -q PLACEHOLDER /run/sunflake/flake/modules/hosts/tower-amd-plain/_hardware-configuration.nix",
            )
            assert rc == 0, "the hardware config on the installed system is still the placeholder"
            out, rc = sh(machine, "test ! -e /mnt/data")
            assert rc == 0, "the unencrypted target has a /data mount point"
            out, rc = sh(machine, "cat /mnt/var/lib/sunflake/home-activation")
            assert rc == 0, "the home activation marker is missing from /mnt"
            plainHomeGen = out.strip()
            assert plainHomeGen.startswith("/nix/store/") and plainHomeGen.endswith("-home-manager-generation"), (
                f"unexpected home generation path: {plainHomeGen!r}"
            )
            out, rc = sh(machine, f"test -x '/mnt{plainHomeGen}/activate' && echo staged")
            assert rc == 0 and "staged" in out, "the home generation is not in the target store"

        append_serial_console(machine)
        machine.send_console("poweroff\n")
        machine.wait_for_shutdown()

        target = create_machine(
            start_command(memory=MEMORY, cdrom=False, name="target", network=False),
            name="target",
        )
        target.start()

        with subtest("the installed disk boots without a LUKS prompt"):
            # No passphrases to answer: wait straight for the serial login banner.
            unlock(target, [])

        with subtest("user can log in with the installer's password"):
            login_prompt(target, "user", "user-login-d4")
            out, rc = sh(target, "id -un")
            assert rc == 0 and out.strip() == "user", f"id -un printed {out!r}"
            out, rc = sh(target, "hostname")
            assert rc == 0 and out.strip() == "tower-amd-plain", f"hostname printed {out!r}"
            out, rc = sh(target, "test ! -e /var/lib/sunflake/initial-passwords")
            assert rc == 0, "the first-boot service left the password hashes behind"
            out, rc = sh(target, "systemctl is-active sunflake-firstboot-home.service")
            assert rc == 0 and out.strip() == "active", f"first-boot home service is not active:\n{out}"
            out, rc = sh(target, "test ! -e /var/lib/sunflake/home-activation")
            assert rc == 0, "the first-boot home activation left its marker behind"
            out, rc = sh(target, "readlink -f ~/.local/state/nix/profiles/home-manager")
            assert rc == 0 and out.strip() == plainHomeGen, (
                f"the home-manager profile points at {out.strip()!r}, want {plainHomeGen!r}"
            )
            out, rc = sh(
                target,
                "test -L ~/.config/hypr/hyprland.lua && test -L ~/.config/caelestia/shell.json && "
                "test -L ~/.config/systemd/user/caelestia.service && echo linked",
            )
            assert rc == 0 and "linked" in out, f"the home files were not linked:\n{out}"
            profile_bin = "~/.nix-profile/bin"
            out, rc = sh(
                target,
                f"test -x {profile_bin}/caelestia && test -x {profile_bin}/ghostty && "
                f"test ! -e {profile_bin}/hermes && test ! -e {profile_bin}/zen-beta && echo base-desktop",
            )
            assert rc == 0 and "base-desktop" in out, (
                f"the staged profile is not the base desktop profile:\n{out}"
            )

        with subtest("tty2 is a console login"):
            target.send_key("ctrl-alt-f2")
            out, rc = sh(target, "( for i in $(seq 1 60); do pgrep -f 'agetty.*tty2' >/dev/null && exit 0; sleep 1; done; exit 1 )")
            assert rc == 0, "no getty appeared on tty2"
            wait_screen(target, r"(?i)login:", timeout=120)
            target.send_chars("user\n", delay=0.05)
            wait_screen(target, r"(?i)password:", timeout=60)
            target.send_chars("user-login-d4\n", delay=0.05)
            out, rc = sh(
                target,
                "( for i in $(seq 1 60); do loginctl list-sessions --no-legend | grep -q 'user.*tty2' && exit 0; sleep 1; done; exit 1 )",
            )
            assert rc == 0, f"user has no session on tty2:\n{out}"

        target.send_monitor_command("system_powerdown")
        target.wait_for_shutdown()
      '';
    };
  };
}
