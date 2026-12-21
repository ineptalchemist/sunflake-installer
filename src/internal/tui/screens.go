package tui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"

	"sunflake/installer/internal/answers"
	"sunflake/installer/internal/engine"
	"sunflake/installer/internal/hosts"
	"sunflake/installer/internal/lsblk"
	"sunflake/installer/internal/theme"
)

// OtherDisk is the disk picker's "Other (type a path)" choice. It is a
// sentinel rather than "": huh selects the option whose value is the zero
// value before a field is bound, so "" would pre-select "Other".
const OtherDisk = "\x00other"

// startForm switches to a phase and installs its form. The caller runs
// form.Init() and hands the returned commands to Bubble Tea.
func (m *model) startForm(p phase, fields ...huh.Field) {
	m.phase = p
	m.form = huh.NewForm(huh.NewGroup(fields...).WithShowHelp(true)).WithTheme(formTheme())
}

// viewForm draws a form screen: the header, then the form, then the hints.
func (m model) viewForm() string {
	step := map[phase]string{
		phaseHost:        "host",
		phaseDisk:        "disk",
		phaseDiskPath:    "disk",
		phaseConfirm:     "confirmation",
		phasePassphrases: "passphrases",
		phasePasswords:   "passwords",
	}[m.phase]
	if m.form == nil {
		return theme.Subtitle.Render(step) + "\n\n" + theme.MutedStyle.Render("Looking for disks…") + "\n"
	}
	return theme.Subtitle.Render(step) + "\n\n" + m.form.View() +
		"\n\n" + theme.Hint.Render("Enter moves on · Esc goes back · Ctrl-C leaves")
}

// startHost is the host screen: one installable host, with the ones that
// are not installable listed and explained.
func (m *model) startHost() {
	options := []huh.Option[string]{}
	var refused []string
	for _, name := range m.opts.Table.Names() {
		host, _ := m.opts.Table.Host(name)
		if err := host.Installable(); err != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		options = append(options, huh.NewOption(
			fmt.Sprintf("%s  (%d LUKS devices)", name, len(host.LuksDevices)), name))
	}
	if m.v.hostChoice == "" && len(options) > 0 {
		m.v.hostChoice = options[0].Value
	}
	field := huh.NewSelect[string]().Title("Host").Options(options...).Value(&m.v.hostChoice)
	if len(refused) > 0 {
		field = field.Description("Not installable here: " + strings.Join(refused, "; "))
	}
	m.startForm(phaseHost, field)
}

// startDisk is the disk screen: every whole disk with its model, size and
// serial, the installer's own disk marked and not selectable, and a way out
// when none of them is the target.
func (m *model) startDisk() {
	options := []huh.Option[string]{}
	for _, d := range engine.InstallableDisks(m.disks, m.installerDisk) {
		// A disk that already holds partitions or mounts is flagged; the
		// pre-flight refuses one with mounted partitions before anything is
		// written, but the warning belongs on the screen too.
		label := diskLabel(d)
		if d.InUse() {
			label += "  ! in use: " + strings.Join(d.AllMountpoints(), ", ")
		}
		options = append(options, huh.NewOption(label, "/dev/"+d.Name))
	}
	options = append(options, huh.NewOption("Other (type a path)", OtherDisk))
	title := "Disk · everything on it is erased"
	if m.diskErr != "" {
		title += " · could not list disks: " + m.diskErr
	}
	if m.installerDisk != "" {
		title += " · the installer runs from /dev/" + m.installerDisk + ", which is not offered"
	}
	m.startForm(phaseDisk, huh.NewSelect[string]().Title(title).Options(options...).Value(&m.v.diskChoice))
}

// diskLabel is one disk's line: path, size, model, serial and bus.
func diskLabel(d lsblk.Disk) string {
	parts := []string{"/dev/" + d.Name, lsblk.GiB(d.Size)}
	if model := strings.TrimSpace(d.Model); model != "" {
		parts = append(parts, model)
	}
	if serial := strings.TrimSpace(d.Serial); serial != "" {
		parts = append(parts, "serial "+serial)
	}
	if d.Tran != "" {
		parts = append(parts, d.Tran)
	}
	return strings.Join(parts, "  ")
}

// startDiskPath is the typed path, for a disk lsblk did not offer.
func (m *model) startDiskPath() {
	m.v.diskPath = m.v.ans.Disk
	m.startForm(phaseDiskPath,
		huh.NewInput().Title("Path of the disk to install to").
			Placeholder("/dev/sdX or /dev/nvme0n1").
			Validate(func(s string) error {
				if !isDevicePath(s) {
					return errors.New("not a whole-disk path such as /dev/sdb")
				}
				return nil
			}).
			Value(&m.v.diskPath),
	)
}

// startConfirm is the wipe confirmation: the exact text, typed.
func (m *model) startConfirm() {
	m.v.ans.Confirm = ""
	want := answers.ExpectedConfirm(m.v.ans.Disk)
	m.startForm(phaseConfirm,
		huh.NewInput().Title("Type "+want+" to confirm").
			Description("This erases the disk. There is no undo.").
			Validate(func(s string) error {
				if s != want {
					return fmt.Errorf("it must be exactly %q", want)
				}
				return nil
			}).
			Value(&m.v.ans.Confirm),
	)
}

// startPassphrases asks for each LUKS device's passphrase, twice. An
// unencrypted host has none, so it goes straight to the account passwords.
func (m *model) startPassphrases() {
	devices := m.host().LuksDevices
	if len(devices) == 0 {
		m.startPasswords()
		return
	}
	m.v.passes, m.v.passConfirm = make([]string, len(devices)), make([]string, len(devices))
	fields := []huh.Field{}
	for i, name := range devices {
		i := i
		fields = append(fields,
			huh.NewInput().Title("Passphrase for the LUKS device "+name).
				EchoMode(huh.EchoModePassword).
				Validate(notEmpty("the passphrase")).
				Value(&m.v.passes[i]),
			huh.NewInput().Title("Repeat the passphrase for "+name).
				EchoMode(huh.EchoModePassword).
				Validate(func(s string) error {
					if s == "" {
						return errors.New("repeat the passphrase")
					}
					if s != m.v.passes[i] {
						return errors.New("the two passphrases differ")
					}
					return nil
				}).
				Value(&m.v.passConfirm[i]),
		)
	}
	m.startForm(phasePassphrases, fields...)
}

// startPasswords asks for the root and user passwords, twice each. Secrets
// are never prefilled from an earlier pass through the screen.
func (m *model) startPasswords() {
	m.v.ans.RootPassword, m.v.ans.UserPassword, m.v.rootConfirm, m.v.userConfirm = "", "", "", ""
	m.startForm(phasePasswords,
		huh.NewInput().Title("Password for root").Description("Also asked at the first boot, before `user` exists.").
			EchoMode(huh.EchoModePassword).Validate(notEmpty("the password")).Value(&m.v.ans.RootPassword),
		huh.NewInput().Title("Repeat the password for root").
			EchoMode(huh.EchoModePassword).
			Validate(sameAs(&m.v.ans.RootPassword, "the two passwords differ")).Value(&m.v.rootConfirm),
		huh.NewInput().Title("Password for user").Description("The account you log in with.").
			EchoMode(huh.EchoModePassword).Validate(notEmpty("the password")).Value(&m.v.ans.UserPassword),
		huh.NewInput().Title("Repeat the password for user").
			EchoMode(huh.EchoModePassword).
			Validate(sameAs(&m.v.ans.UserPassword, "the two passwords differ")).Value(&m.v.userConfirm),
	)
}

func notEmpty(what string) func(string) error {
	return func(s string) error {
		if s == "" {
			return errors.New("enter " + what)
		}
		return nil
	}
}

func sameAs(other *string, msg string) func(string) error {
	return func(s string) error {
		if s == "" {
			return errors.New("repeat the password")
		}
		if s != *other {
			return errors.New(msg)
		}
		return nil
	}
}

// isDevicePath is the shape of a disk path the engine accepts.
func isDevicePath(s string) bool {
	return len(s) > 5 && strings.HasPrefix(s, "/dev/") && !strings.ContainsAny(s, " \"\n\t$")
}

// updateForm feeds a huh form and moves on when it is completed.
func (m model) updateForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.form == nil {
		return m, nil
	}
	next, cmd := m.form.Update(msg)
	m.form, _ = next.(*huh.Form)
	if m.form.State != huh.StateCompleted {
		return m, cmd
	}
	return m.formDone()
}

// formDone is the transition after a screen's form completed.
func (m model) formDone() (tea.Model, tea.Cmd) {
	switch m.phase {
	case phaseHost:
		m.v.ans.Host = m.v.hostChoice
		m.startDisk()
	case phaseDisk:
		if m.v.diskChoice == OtherDisk {
			m.startDiskPath()
		} else {
			m.v.ans.Disk = m.v.diskChoice
			m.startConfirm()
		}
	case phaseDiskPath:
		m.v.ans.Disk = m.v.diskPath
		m.startConfirm()
	case phaseConfirm:
		m.startPassphrases()
	case phasePassphrases:
		if m.v.ans.LuksPassphrases == nil {
			m.v.ans.LuksPassphrases = map[string]string{}
		}
		for i, name := range m.host().LuksDevices {
			m.v.ans.LuksPassphrases[name] = m.v.passes[i]
		}
		m.startPasswords()
	case phasePasswords:
		m.phase, m.form = phaseReview, nil
		return m, nil
	}
	return m, m.formCmd()
}

// host is the chosen host in the table.
func (m model) host() *hosts.Host {
	host, _ := m.opts.Table.Host(m.v.ans.Host)
	return host
}
