# VM tests for the installer ISO: `nix build .#installerTests.smoke` and
# `nix build .#installerTests.e2e`.
#
# They are a top-level output, not `checks`: both need KVM, and `nix flake
# check` runs in the sandboxed agent without it. The ISO itself is what boots
# here (`self.installerIso`, through OVMF, from the cdrom), so this is the
# check to run before writing a USB stick. The design is
# plan/sunflake-installer-v3-plan.md ("Tests").
#
#   smoke  boots the ISO, sees the TUI start on tty1, leaves it with Ctrl-C and
#          runs the engine's read-only paths (`hosts`, `run --dry-run`, and a
#          refused pre-flight). Minutes with KVM.
#   e2e    the dress rehearsal: installs `tower-amd` onto a blank disk, reboots
#          from the disk, answers the two LUKS prompts and logs in. It
#          downloads the whole `tower-amd` closure inside the VM.
#   e2ePlain  the same for `tower-amd-plain`: installs and reboots with no LUKS
#          prompt, then logs in as the user the first-boot service created.
#
# How the driver talks to the guest. Neither the ISO nor the installed system
# carries the test instrumentation, so there is no `machine.succeed`: the
# driver has the keyboard, the screen (OCR) and the serial port, nothing else.
# The ISO's boot entry puts the kernel console on tty0 only, so:
#
#   - The one thing that needs the screen — the installer starting by itself
#     on tty1 — is read with OCR. Not for the word "sunflake": the CD label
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
# Two things `nix build` does by default that matter here:
#
#   - The build sandbox has no network. QEMU's user networking still gives the
#     guest an address, but nothing answers. `smoke` does not care (`--dry-run`
#     is read-only and makes no request). `e2e` cannot work that way: run it
#     with the sandbox off, `nix build .#installerTests.e2e --option sandbox
#     false`. It checks the network before booting anything and fails at once
#     with a reason, rather than an hour later.
#   - It needs 8 GiB of free RAM for `e2e`, and room for the installed system
#     in the temporary directory: the `tower-amd` closure lands on the blank disk
#     for real.
{
  self,
  inputs,
  ...
}:
let
  system = "x86_64-linux";
  pkgs = inputs.nixpkgs.legacyPackages.${system};
  inherit (pkgs) lib;

  # The test's answers install `tower-amd` and `tower-amd-plain`; refuse to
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

  # Same flags as the test framework's own launcher for x86_64 (nixos/lib/
  # qemu-common.nix): KVM when there is one, TCG otherwise — except `q35`
  # instead of the default `pc` machine: under OVMF+KVM, GRUB's EFI kernel
  # loader hangs reading the kernel from `pc`'s PIIX3 IDE ATAPI `-cdrom`,
  # whereas `q35` attaches `-cdrom` to AHCI SATA and keeps `DISK` as `/dev/vda`.
  qemu = "${pkgs.qemu_test}/bin/qemu-system-x86_64 -machine q35,accel=kvm:tcg -cpu max";

  # The blank target disk, as a sparse qcow2 in the store. The test copies it
  # into its build directory before QEMU writes to it.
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
  # legitimate `nixos-install --no-root-passwd` flag.
  secrets = [
    "cryptroot-unlock-a1"
    "vault-unlock-b2"
    "root-login-c3"
    "user-login-d4"
  ];

  # Shared by both test scripts: the VMs, and the helpers that read and write
  # the serial console. Markers are split in the typed text (`__B""EGIN__`) so
  # the terminal's echo of a command can never be mistaken for its output.
  prelude = ''
    import os
    import re
    import shutil
    import time
    import urllib.request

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


    def host_has_network() -> bool:
        try:
            with urllib.request.urlopen("https://cache.nixos.org/nix-cache-info", timeout=20) as r:
                return r.status == 200
        except Exception:
            return False


    def start_command(memory: int, cdrom: bool) -> str:
        args = [
            "${qemu}",
            "-m", str(memory),
            "-smp", "4",
            "-netdev", "user,id=net0",
            "-device", "virtio-net-pci,netdev=net0",
            # OVMF: read-only code, writable variables. nixos-install adds a
            # Boot#### entry, and the second boot finds the disk through it.
            "-drive", "if=pflash,format=raw,unit=0,readonly=on,file=${pkgs.OVMF.firmware}",
            "-drive", "if=pflash,format=raw,unit=1,file=" + EFI_VARS,
            "-drive", "file=" + DISK + ",if=virtio,format=qcow2,cache=writeback,werror=report",
        ]
        if cdrom:
            args += ["-cdrom", "${isoPath}"]
        return " ".join(args)


    def search_log(
        m: QemuMachine, pattern: str, start: int = 0, timeout: int = 300
    ) -> tuple[re.Match[str], int]:
        """Wait until `pattern` matches the serial log after offset `start`.
        Returns the match and the offset just past it, for the next wait."""
        deadline = time.monotonic() + timeout
        while True:
            text = m.get_console_log()[start:]
            hit = re.search(pattern, text)
            if hit is not None:
                return hit, start + hit.end()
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
        script = cmd + "\necho \"RC=$?\" > /tmp/sunflake-test.rc\n"
        encoded = base64.b64encode(script.encode()).decode()
        lines = (
            ['echo __B""EGIN__']
            + ['printf %s ' + encoded[i:i + 76] + ' ' + ('>' if i == 0 else '>>') + ' /tmp/sunflake-test.b64' for i in range(0, len(encoded), 76)]
            + [
                "base64 -d /tmp/sunflake-test.b64 > /tmp/sunflake-test.sh",
                "bash /tmp/sunflake-test.sh > /tmp/sunflake-test.out 2>&1",
                'cat /tmp/sunflake-test.rc /tmp/sunflake-test.out; echo; echo __E""ND__',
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


    def login(m: QemuMachine, user: str, password: str, tries: int = 12) -> None:
        """Log in on the serial console and wait for a shell.

        The login and password prompts end without a newline, so the driver
        never sees them; an echoed marker is the proof of a shell. A failed
        attempt just comes back to the login prompt, so this retries: on the
        installed system the account gets its password from a first-boot
        service, which may still be running."""
        for attempt in range(tries):
            start = len(m.get_console_log())
            m.send_console("\n")
            time.sleep(1)
            m.send_console(user + "\n")
            time.sleep(2)
            m.send_console(password + "\n")
            time.sleep(2)
            m.send_console('echo __LO""GIN__$(id -un)\n')
            try:
                wait_log(m, r"(?m)^" + ANSI_LEAD + r"__LOGIN__" + re.escape(user) + ANSI_TRAIL + r"$", start, 30)
                return
            except AssertionError:
                time.sleep(10)
        raise AssertionError(f"could not log in as {user} on the serial console")


    def unlock(m: QemuMachine, passphrases: list[tuple[str, str]]) -> int:
        """Answer the LUKS prompts of the installed system; returns the log offset.

        The passphrase prompt ends without a newline, and the driver's console
        log is line-buffered, so the prompt itself never appears there: there
        is nothing to wait for by name. Instead this waits for each device's
        "Starting Cryptography Setup" line, sends that device's passphrase in
        the order the initrd asks for them (the order given), and finally
        waits for the login banner. A passphrase sent before its prompt is
        pending is not lost: it stays in the tty's input buffer."""
        greeting = r"Welcome to NixOS.*ttyS0"
        pos = 0
        for name, secret in passphrases:
            # No anchor and no trailing "...": the console interleaves ANSI
            # codes ("Starting \e[0;1;39mCryptography Setup for vault\e[0m...").
            pos = wait_log(m, rf"Cryptography Setup for {re.escape(name)}", pos, 900)
            time.sleep(3)
            m.send_console(secret + "\n")
            time.sleep(3)
        return wait_log(m, greeting, pos, 900)
        return pos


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
        machine = create_machine(start_command(memory=MEMORY, cdrom=True), name="installer")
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
            login(machine, "root", "")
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
  '';

  # The prelude, completed with what differs between the two tests.
  mkTest =
    name: timeout: memory: script:
    pkgs.testers.runNixOSTest {
      name = "sunflake-installer-${name}";
      nodes = { };
      enableOCR = true;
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
          SECRETS = ${builtins.toJSON secrets}
        ''
        + script;
    };
in
{
  installerTests = {
    smoke = mkTest "smoke" (2 * 60 * 60) 2048 ''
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

      with subtest("--dry-run prints the plan and exits 0"):
          sh(machine, ANSWERS)

          out, rc = sh(machine, "sunflake-install run --answers ${answersFile} --dry-run")
          assert rc == 0, f"--dry-run exited {rc}:\n{out}"
          assert "disko" in out, f"the plan does not mention disko:\n{out}"
          assert "nixos-install" in out, f"the plan does not mention nixos-install:\n{out}"
          leaked = [s for s in SECRETS if s in out]
          assert leaked == [], f"--dry-run printed secrets: {leaked}"

      with subtest("the unencrypted host plans without LUKS or /mnt/data"):
          sh(machine, PLAIN_ANSWERS)
          out, rc = sh(machine, "sunflake-install run --answers /tmp/answers-plain.json --dry-run")
          assert rc == 0, f"plain --dry-run exited {rc}:\n{out}"
          assert "mountpoint -q /mnt/agents" in out, f"the plain plan is missing /mnt/agents:\n{out}"
          for bad in ("cryptroot", "vault", "/mnt/data", "/run/sunflake/luks-"):
              assert bad not in out, f"the plain plan mentions {bad!r}:\n{out}"

      with subtest("a wrong confirm is refused before anything is touched"):
          sh(machine, WRONG_ANSWERS)
          out, rc = sh(machine, "sunflake-install run --answers /tmp/answers-wrong.json --dry-run")
          assert rc == 2, f"a wrong confirm exited {rc}, expected 2:\n{out}"

      machine.send_console("poweroff\n")
      machine.wait_for_shutdown()
    '';

    e2e = mkTest "e2e" (8 * 60 * 60) 8192 ''
      if not host_has_network():
          raise RuntimeError(
              "the builder has no network, so the VM cannot reach cache.nixos.org. "
              "This test downloads the tower-amd closure inside the VM: build it with "
              "`nix build .#installerTests.e2e --option sandbox false`."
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

      with subtest("the engine installs tower-amd onto the blank disk"):
          sh(machine, ANSWERS)
          out, rc = sh(machine, "sunflake-install run --answers ${answersFile}", timeout=4 * 60 * 60)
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
              "! grep -q PLACEHOLDER /run/sunflake/flake/modules/hosts/tower-amd/_hardware-configuration.nix",
          )
          assert rc == 0, "the hardware config on the installed system is still the placeholder"

      # The one edit to the installed system: put the kernel console on the
      # serial port, so the LUKS prompts and the login can be read exactly.
      # Appended, not prepended: when several console= are given, the last one
      # is /dev/console, and systemd's passphrase prompt goes there.
      sh(
          machine,
          "for f in /mnt/boot/loader/entries/*.conf; do\n"
          + "  if grep -q '^options ' \"$f\"; then sed -i 's/^options \\(.*\\)$/options \\1 console=ttyS0,115200n8/' \"$f\";\n"
          + "  else echo 'options console=ttyS0,115200n8' >> \"$f\"; fi\ndone",
      )
      sh(machine, "sync")
      machine.send_console("poweroff\n")
      machine.wait_for_shutdown()

      target = create_machine(start_command(memory=MEMORY, cdrom=False), name="target")
      target.start()

      with subtest("the installed disk asks for the two passphrases"):
          # Ends at the login prompt of the serial console: the first thing
          # after the prompts that the driver can read.
          unlock(target, [("cryptroot", "cryptroot-unlock-a1"), ("vault", "vault-unlock-b2")])

      with subtest("user can log in with the installer's password"):
          login(target, "user", "user-login-d4")
          out, rc = sh(target, "id -un")
          assert rc == 0 and out.strip() == "user", f"id -un printed {out!r}"
          out, rc = sh(target, "hostname")
          assert rc == 0 and out.strip() == "tower-amd", f"hostname printed {out!r}"
          out, rc = sh(target, "test ! -e /var/lib/sunflake/initial-passwords")
          assert rc == 0, "the first-boot service left the password hashes behind"

      # tty2 is a console login: Ctrl-Alt-F2, then user and the password, on
      # the keyboard. The screen is not read back (that would be OCR again);
      # logind's session list says whether the login succeeded, and tty2's own
      # `id -un` cannot be seen from here.
      with subtest("tty2 is a console login"):
          target.send_key("ctrl-alt-f2")
          out, rc = sh(target, "( for i in $(seq 1 60); do pgrep -f 'agetty.*tty2' >/dev/null && exit 0; sleep 1; done; exit 1 )")
          assert rc == 0, "no getty appeared on tty2"
          time.sleep(3)
          for attempt in range(3):
              target.send_chars("user\n", delay=0.05)
              time.sleep(3)
              target.send_chars("user-login-d4\n", delay=0.05)
              time.sleep(5)
              out, rc = sh(target, "loginctl list-sessions --no-legend | grep -q 'user.*tty2'")
              if rc == 0:
                  break
          assert rc == 0, f"user has no session on tty2:\n{out}"

      target.send_monitor_command("system_powerdown")
      target.wait_for_shutdown()
    '';

    e2ePlain = mkTest "e2e-plain" (8 * 60 * 60) 8192 ''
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

      # Same one edit as e2e: put the kernel console on the serial port so the
      # login and getty output can be read exactly.
      sh(
          machine,
          "for f in /mnt/boot/loader/entries/*.conf; do\n"
          + "  if grep -q '^options ' \"$f\"; then sed -i 's/^options \\(.*\\)$/options \\1 console=ttyS0,115200n8/' \"$f\";\n"
          + "  else echo 'options console=ttyS0,115200n8' >> \"$f\"; fi\ndone",
      )
      sh(machine, "sync")
      machine.send_console("poweroff\n")
      machine.wait_for_shutdown()

      target = create_machine(start_command(memory=MEMORY, cdrom=False), name="target")
      target.start()

      with subtest("the installed disk boots without a LUKS prompt"):
          # No passphrases to answer: wait straight for the serial login banner.
          unlock(target, [])

      with subtest("user can log in with the installer's password"):
          login(target, "user", "user-login-d4")
          out, rc = sh(target, "id -un")
          assert rc == 0 and out.strip() == "user", f"id -un printed {out!r}"
          out, rc = sh(target, "hostname")
          assert rc == 0 and out.strip() == "tower-amd-plain", f"hostname printed {out!r}"
          out, rc = sh(target, "test ! -e /var/lib/sunflake/initial-passwords")
          assert rc == 0, "the first-boot service left the password hashes behind"

      with subtest("tty2 is a console login"):
          target.send_key("ctrl-alt-f2")
          out, rc = sh(target, "( for i in $(seq 1 60); do pgrep -f 'agetty.*tty2' >/dev/null && exit 0; sleep 1; done; exit 1 )")
          assert rc == 0, "no getty appeared on tty2"
          time.sleep(3)
          for attempt in range(3):
              target.send_chars("user\n", delay=0.05)
              time.sleep(3)
              target.send_chars("user-login-d4\n", delay=0.05)
              time.sleep(5)
              out, rc = sh(target, "loginctl list-sessions --no-legend | grep -q 'user.*tty2'")
              if rc == 0:
                  break
          assert rc == 0, f"user has no session on tty2:\n{out}"

      target.send_monitor_command("system_powerdown")
      target.wait_for_shutdown()
    '';
  };
}
