package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/hosts"
)

// The ten steps after the pre-flight, in order. The names are what the log
// and the dry-run show.
const (
	stepNetwork     = "Network"
	stepWorkingCopy = "Working copy"
	stepSecrets     = "Secrets"
	stepEvaluate    = "Evaluate"
	stepPartition   = "Partition"
	stepInstall     = "Install"
	stepPasswords   = "Passwords"
	stepRepository  = "Repository"
	stepHome        = "Home environment"
	stepVerify      = "Verify"
)

// action is one thing a step does: run argv (with optional stdin, and either
// captured or logged stdout), or call run. Actions are data so that a
// dry-run can print exactly what a real run would execute.
type action struct {
	desc string // shown in the dry-run; never a secret
	argv []string
	// hint replaces Go's "exit status 1" when the command fails.
	hint string
	// stdin is piped to the process when secret is set. It is never printed.
	stdin  string
	secret bool
	// capture receives stdout instead of the log (a hash, a hardware config).
	capture *string
	run     func(ctx context.Context, e *env) error
}

func (act action) do(ctx context.Context, e *env) error {
	if act.run != nil {
		if act.desc != "" {
			e.log.Printf("%s", act.desc)
		}
		return act.run(ctx, e)
	}
	var stdin io.Reader
	if act.secret {
		stdin = strings.NewReader(act.stdin + "\n")
	}
	if act.capture != nil {
		var buf bytes.Buffer
		if err := e.runner.Run(ctx, act.argv, stdin, &buf); err != nil {
			return act.wrap(err)
		}
		*act.capture = strings.TrimSpace(buf.String())
		return nil
	}
	return act.wrap(e.runner.Run(ctx, act.argv, stdin, nil))
}

// wrap adds hint to a command's error, since "exit status 1" alone does not
// say what was being checked.
func (act action) wrap(err error) error {
	if err == nil || act.hint == "" {
		return err
	}
	return fmt.Errorf("%s: %w", act.hint, err)
}

// Step is a named group of actions.
type Step struct {
	Name    string
	actions []action
}

func command(argv ...string) action { return action{argv: argv} }

// PassFile is where the passphrase for a LUKS device lives during the
// install; _disko-wrapper.nix points disko at the same path.
func PassFile(stateDir, device string) string {
	return fmt.Sprintf("%s/luks-%s.pass", stateDir, device)
}

// Plan is the whole install as data. It has no side effects, so the dry-run
// and the real run print and execute the same thing.
func Plan(a answers.Answers, host *hosts.Host, table *hosts.Table, p Paths) []Step {
	mounts := host.MountPoints
	if len(mounts) == 0 {
		mounts = MountPoints
	}
	steps := []Step{{Name: stepNetwork}}

	// 2. Working copy: the medium is read-only, and the hardware config is
	// generated on this machine.
	working := Step{Name: stepWorkingCopy, actions: []action{{
		desc: fmt.Sprintf("copy %s to %s (modes kept, made writable)", p.IsoRoot, p.FlakeDir),
		run: func(_ context.Context, e *env) error {
			return replaceTree(e.paths.IsoRoot, e.paths.FlakeDir)
		},
	}}}
	if host.GenerateHardwareConfig {
		hwPath := p.FlakeDir + "/" + host.HardwareConfig
		var generated string
		working.actions = append(working.actions,
			action{
				argv:    []string{"nixos-generate-config", "--show-hardware-config", "--no-filesystems"},
				capture: &generated,
				desc:    "stdout becomes " + hwPath,
			},
			action{
				run: func(_ context.Context, e *env) error {
					if generated == "" {
						return fmt.Errorf("nixos-generate-config printed nothing")
					}
					return writeFile(e.paths.FlakeDir+"/"+e.host.HardwareConfig, generated+"\n", 0o644, 0o755)
				},
			})
	}
	steps = append(steps, working)

	// 3. Secrets: passphrases go to files disko reads; the wrapper call
	// names the disk. Neither is printed.
	wrapper, wrapperErr := DiskWrapper(p.WrapperPath, a.Disk, host.DiskoConfig)
	secrets := Step{Name: stepSecrets}
	for _, name := range host.LuksDevices {
		name, pass := name, a.LuksPassphrases[name]
		secrets.actions = append(secrets.actions, action{
			desc: fmt.Sprintf("write %s (0600)", PassFile(p.StateDir, name)),
			run: func(_ context.Context, e *env) error {
				return writeSecret(PassFile(e.paths.StateDir, name), pass)
			},
		})
	}
	secrets.actions = append(secrets.actions, action{
		desc: "write " + p.DiskNix + ": " + strings.TrimSpace(wrapper),
		run: func(_ context.Context, e *env) error {
			if wrapperErr != nil {
				return wrapperErr
			}
			return writeFile(e.paths.DiskNix, wrapper, 0o644, 0o700)
		},
	})
	steps = append(steps, secrets)

	// 4. Evaluate before destroying anything.
	steps = append(steps, Step{Name: stepEvaluate, actions: []action{
		command("disko", "--dry-run", "--mode", "destroy,format,mount", "--yes-wipe-all-disks", p.DiskNix),
	}})

	// 5. Partition, then make sure every subvolume is where it should be.
	partition := Step{Name: stepPartition, actions: []action{
		command("disko", "--mode", "destroy,format,mount", "--yes-wipe-all-disks", p.DiskNix),
	}}
	for _, m := range mounts {
		mount := m
		partition.actions = append(partition.actions, action{
			argv: []string{"mountpoint", "-q", mount},
			hint: mount + " is not mounted",
			desc: "check that " + mount + " is mounted",
		})
	}
	// nixos-install refuses a target it cannot traverse, and every service
	// that drops privileges needs to exec out of the store. disko creates the
	// mount points with mount's X-mount.mkdir, which honours the umask, so a
	// root shell running under 077 leaves them at 0700 -- /nix included, and
	// then no non-root process (SDDM, any DynamicUser unit) can exec anything.
	for _, m := range mounts {
		mount := m
		partition.actions = append(partition.actions, action{
			argv: []string{"chmod", "0755", mount},
			desc: "make " + mount + " traversable",
		})
	}
	steps = append(steps, partition)

	// 6. Install: the system is built from the working copy, with the
	// private inputs read from the medium instead of GitHub.
	install := []string{
		"nixos-install", "--root", p.Target,
		"--flake", p.FlakeDir + "#" + a.Host,
		"--no-write-lock-file", "--no-channel-copy", "--no-root-passwd",
	}
	for _, name := range table.PrivateInputs {
		install = append(install, "--override-input", name, "path:"+p.IsoRepos+"/"+name)
	}
	// nixos-install's bootloader step ends with `umount -R /mnt`: the target is
	// gone when it returns. Mount it again before anything writes to it.
	installActions := []action{command(install...), command("disko", "--mode", "mount", p.DiskNix)}
	for _, m := range mounts {
		mount := m
		installActions = append(installActions, action{
			argv: []string{"mountpoint", "-q", mount},
			hint: mount + " is not mounted after the install",
			desc: "check that " + mount + " is mounted again",
		})
	}
	for _, m := range mounts {
		mount := m
		installActions = append(installActions, action{
			argv: []string{"chmod", "0755", mount},
			desc: "make " + mount + " traversable",
		})
	}
	steps = append(steps, Step{Name: stepInstall, actions: installActions})

	// 7. Passwords: hashed now, applied on the first boot.
	var rootHash, userHash string
	passwords := Step{Name: stepPasswords, actions: []action{
		{argv: []string{"openssl", "passwd", "-6", "-stdin"}, stdin: a.RootPassword, secret: true, capture: &rootHash,
			desc: "hash the root password"},
		{argv: []string{"openssl", "passwd", "-6", "-stdin"}, stdin: a.UserPassword, secret: true, capture: &userHash,
			desc: "hash the user password"},
		{desc: fmt.Sprintf("write %s (0600, root)", p.PasswordsFile), run: func(_ context.Context, e *env) error {
			for _, h := range []string{rootHash, userHash} {
				if !strings.HasPrefix(h, "$6$") {
					return fmt.Errorf("openssl passwd did not return a SHA-512 hash")
				}
			}
			content := "root:" + rootHash + "\nuser:" + userHash + "\n"
			if err := writeFile(e.paths.PasswordsFile, content, 0o600, 0o700); err != nil {
				return err
			}
			// writeFile created the directory 0700; the installer runs as
			// root, so both are root's already unless something made them
			// first. chownRoot ignores a refusal to give files to root.
			_ = os.Chmod(e.paths.PasswordsDir, 0o700)
			chownRoot(e.paths.PasswordsDir)
			return chownRoot(e.paths.PasswordsFile)
		}},
	}}
	steps = append(steps, passwords)

	// 8. Repository: a writable checkout for `user`, owned by `user`.
	steps = append(steps, Step{Name: stepRepository, actions: []action{
		{desc: fmt.Sprintf("copy %s to %s (made writable)", p.FlakeDir, p.RepoTarget), run: func(_ context.Context, e *env) error {
			return replaceTree(e.paths.FlakeDir, e.paths.RepoTarget)
		}},
		command("chown", "-R", "1001:100", p.RepoTarget),
	}})

	// 9. Home environment: build the base desktop Home Manager generation into
	// the target store, so the first boot needs no network or rebuild. The
	// host table names the profile (`user@<host>-desktop`); the full app/agent
	// suite (`user@<host>`) is deliberately left for a later `rebuild home`,
	// because building that much uncached external software inside the
	// installer is heavy and slow. The generation's closure is in the same
	// store nixos-install just built; --out-link creates a GC root in the
	// target so a GC cannot remove it before the first-boot activation runs.
	homeRef := p.FlakeDir + `#homeConfigurations."` + host.DesktopHome + `".activationPackage`
	homeBuild := []string{
		"nix", "build",
		"--store", p.Target,
		"--extra-substituters", "auto?trusted=1",
		// The desktop closure still pulls the external Quickshell/Caelestia
		// stack and the nixpkgs desktop packages. Four parallel HTTP downloads
		// kept Nix's resident memory around 1.1 GiB here, while the default 25
		// OOM'd during the larger home build in the 8 GiB installer VM.
		"--option", "http-connections", "4",
		"--no-write-lock-file",
		"--out-link", p.Target + "/nix/var/nix/gcroots/sunflake-home-activation",
		"--print-out-paths",
		homeRef,
	}
	for _, name := range table.PrivateInputs {
		homeBuild = append(homeBuild, "--override-input", name, "path:"+p.IsoRepos+"/"+name)
	}
	var homeGeneration string
	steps = append(steps, Step{Name: stepHome, actions: []action{
		{
			argv:    homeBuild,
			capture: &homeGeneration,
			hint:    "building the Home Manager generation",
			desc:    "build " + homeRef + " into the target store",
		},
		{desc: fmt.Sprintf("stage %s with the generation path", p.HomeMarker), run: func(_ context.Context, e *env) error {
			generation := strings.TrimSpace(homeGeneration)
			if !strings.HasPrefix(generation, "/nix/store/") || !strings.HasSuffix(generation, "-home-manager-generation") {
				return fmt.Errorf("nix build returned unexpected home generation path %q", generation)
			}
			activate := e.paths.Target + generation + "/activate"
			info, err := os.Stat(activate)
			if err != nil {
				return fmt.Errorf("the Home Manager generation %s is missing from the target store: %w", generation, err)
			}
			if info.Mode().Perm()&0o111 == 0 {
				return fmt.Errorf("%s is not executable", activate)
			}
			if err := writeFile(e.paths.HomeMarker, generation+"\n", 0o600, 0o700); err != nil {
				return err
			}
			_ = os.Chmod(e.paths.PasswordsDir, 0o700)
			if err := chownRoot(e.paths.PasswordsDir); err != nil {
				return err
			}
			return chownRoot(e.paths.HomeMarker)
		}},
	}})

	// 10. Verify, then leave the receipt.
	steps = append(steps, Step{Name: stepVerify, actions: []action{
		{run: func(_ context.Context, e *env) error {
			for _, path := range []string{e.paths.PasswordsFile, e.paths.HomeMarker, e.paths.RepoTarget} {
				if _, err := os.Stat(path); err != nil {
					return fmt.Errorf("%s is missing after the install", path)
				}
			}
			// Not os.Stat: the profile is a link chain ending in an absolute
			// /nix/store path, and that store belongs to the target. From the
			// installer, /nix/store is the ISO's, which does not hold the
			// target's system closure, so following the link says "missing"
			// even when the profile was registered. The link itself is the
			// thing nixos-install creates.
			if _, err := os.Lstat(e.paths.ProfilesLink); err != nil {
				return fmt.Errorf("%s is missing after the install", e.paths.ProfilesLink)
			}
			return writeFile(e.paths.DoneFile, "done\n", 0o600, 0o700)
		}},
		{run: func(_ context.Context, e *env) error {
			e.log.Printf("\n%s", Receipt(a.Host, host))
			return nil
		}},
	}})
	return steps
}

// vaultDevice is the LUKS device sunflake keeps out of stage 1: its storage
// module sets `crypttabExtraOpts = [ "noauto" ]` because the vault only backs
// /data, which is mounted on demand. Boot does not ask for it.
const vaultDevice = "vault"

// splitLuksDevices separates the LUKS devices boot unlocks from the vault.
// Every device but the vault is asked for at boot; the vault is unlocked by
// hand when /data is needed.
func splitLuksDevices(devices []string) (boot []string, hasVault bool) {
	for _, d := range devices {
		if d == vaultDevice {
			hasVault = true
			continue
		}
		boot = append(boot, d)
	}
	return boot, hasVault
}

// bootPromptLine says which passphrases boot asks for.
func bootPromptLine(boot []string) string {
	if len(boot) == 1 {
		return fmt.Sprintf("At boot you will be asked for the LUKS passphrase of `%s` only.", boot[0])
	}
	return fmt.Sprintf("At boot you will be asked for the LUKS passphrase of each of: `%s`.", strings.Join(boot, "`, `"))
}

// Receipt is what the human reads when the install is done. hostName is the
// host's name in the flake. It describes the boots, not the install: the
// installer collected a passphrase for every LUKS device (disko needs both to
// format), but only the devices stage 1 unlocks are asked for at boot.
func Receipt(hostName string, host *hosts.Host) string {
	boot, hasVault := splitLuksDevices(host.LuksDevices)
	lines := []string{
		fmt.Sprintf("sunflake is installed on this machine as %q.", hostName),
		"",
		"First boot:",
	}
	var steps []string
	if len(boot) > 0 {
		steps = append(steps, bootPromptLine(boot))
	}
	steps = append(steps,
		"Log in as `user` with the user password you chose, or as `root`\n     with the root password. The first boot applies them and activates the\n     prebuilt desktop Home Manager environment before the display manager,\n     so Hyprland + Caelestia and its everyday utilities are ready at the\n     first login.")
	for i, step := range steps {
		lines = append(lines, fmt.Sprintf("  %d. %s", i+1, step))
	}
	if hasVault {
		lines = append(lines,
			"",
			fmt.Sprintf("`%s` is not unlocked at boot, so /data is not mounted. Unlock it on demand with its own passphrase:", vaultDevice),
			"  sudo systemctl start systemd-cryptsetup@"+vaultDevice+".service && sudo mount /data",
			"Close it again with:",
			"  sudo umount /data && sudo systemctl stop systemd-cryptsetup@"+vaultDevice+".service",
		)
	}
	lines = append(lines,
		"",
		"The repository is in ~/Projects/sunflake for `user`; run `rebuild home`\nwhen you want the optional app and agent suite (browser, editors,\nLibreOffice, Hermes, Albedo, Bonsai, Cognee) or later desktop updates.",
		"If the home environment fails to activate, SDDM stays stopped and the error is in /var/lib/sunflake/home-activation.log and `journalctl -u sunflake-firstboot-home`.",
	)
	return strings.Join(lines, "\n")
}

// Render is the dry-run (and the log's) view of the plan: the steps and the
// exact commands, with secrets replaced. network is the probe's outcome,
// which the dry-run reports but does not act on.
func Render(steps []Step, network NetResult, dryRun bool) string {
	var b strings.Builder
	if dryRun {
		fmt.Fprintf(&b, "\nDry run: the pre-flight passed and nothing below was run.\n")
	}
	for i, s := range steps {
		fmt.Fprintf(&b, "\n[%d/%d] %s\n", i+1, len(steps), s.Name)
		if s.Name == stepNetwork {
			fmt.Fprintf(&b, "  %s\n", network)
			continue
		}
		for _, act := range s.actions {
			if act.run != nil {
				if act.desc != "" {
					fmt.Fprintf(&b, "  %s\n", act.desc)
				}
				continue
			}
			fmt.Fprintf(&b, "  $ %s", strings.Join(act.argv, " "))
			if act.secret {
				b.WriteString("   # stdin: <redacted>")
			}
			if act.capture != nil {
				b.WriteString("   # stdout captured, not logged")
			}
			b.WriteString("\n")
			if act.desc != "" {
				fmt.Fprintf(&b, "      %s\n", act.desc)
			}
		}
	}
	return b.String()
}
