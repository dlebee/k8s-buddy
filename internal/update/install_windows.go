package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/dlebee/k8s-buddy/internal/proc"
)

// Who signs the releases, and which of Microsoft's authorities says so.
const (
	winSigner = "David Lebee"
	winIssuer = "Microsoft ID Verified "
)

const (
	finishFlag = "--finish-update"
	planName   = "plan.json"
)

// plan is what the helper reads: the unexported place spelled out.
type plan struct {
	upgrade
	Kind, Exe, Target string
	PID               int
}

// helperPipe stays open until this process ends, which is what the helper waits for.
var helperPipe *os.File

// startHelper starts a copy of k8s-buddy that outlives it: once k8s-buddy has ended it runs the
// installer, if there is one, and starts the new version. A copy, because the installer replaces the
// original.
func (u upgrade) startHelper() error {
	work := filepath.Dir(u.File)
	b, err := json.Marshal(plan{upgrade: u, Kind: u.kind, Exe: u.exe, Target: u.target, PID: os.Getpid()})
	if err != nil {
		return err
	}
	planFile := filepath.Join(work, planName)
	if err := os.WriteFile(planFile, b, 0o600); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if u.kind == "exe" {
		self = u.target + ".old" // where the running program is by now
	}
	src, err := os.Open(self)
	if err != nil {
		return err
	}
	defer src.Close()
	helper, err := saveProgram(src, filepath.Join(work, "k8s-buddy-update.exe"))
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := proc.Background(exec.Command(helper, finishFlag, planFile))
	cmd.Dir = u.DataDir
	cmd.Stdin = r
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP // a Ctrl+C isn't for it
	if err := cmd.Start(); err != nil {
		w.Close()
		return err
	}
	helperPipe = w
	// Lets Windows' permission question come to the front instead of blinking in the taskbar.
	_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow").Call(uintptr(cmd.Process.Pid))
	return cmd.Process.Release()
}

// FinishUpdate is the helper's side. It reports whether this process is the helper.
func FinishUpdate(args []string) bool {
	if len(args) != 2 || args[0] != finishFlag {
		return false
	}
	b, err := os.ReadFile(args[1])
	if err != nil {
		return true
	}
	var p plan
	if json.Unmarshal(b, &p) != nil {
		return true
	}
	old, findErr := os.FindProcess(p.PID)
	_, _ = io.Copy(io.Discard, os.Stdin)
	if findErr == nil {
		_, _ = old.Wait()
	}
	if p.Kind == "msi" {
		res := result{From: p.From, To: p.To}
		if err := runInstaller(p); err != nil {
			res.Error = err.Error()
		}
		res.At = time.Now()
		_ = writeResult(p.DataDir, res)
	} else {
		// Its last handles may take a moment to go.
		for range 20 {
			if err := os.Remove(p.Target + ".old"); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	cmd := exec.Command(p.Exe, p.Args...)
	cmd.Dir = p.Dir
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
	return true
}

func runInstaller(p plan) error {
	// Nothing can change the file from here until the installer is done with it.
	name, err := windows.UTF16PtrFromString(p.File)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), p.File)
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != p.SHA256 {
		return errors.New("the installer changed after it was downloaded")
	}
	if err := verifySigner(context.Background(), p.File); err != nil {
		return err
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	// Shows its progress; Windows asks for permission.
	log := filepath.Join(p.DataDir, "update-install.log")
	err = exec.Command(filepath.Join(sys, "msiexec.exe"), "/i", p.File, "/passive", "/norestart", "/l*", log).Run()
	return installerError(err, log)
}

func installerError(err error, log string) error {
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	switch code := exit.ExitCode(); syscall.Errno(code) {
	case windows.ERROR_SUCCESS_REBOOT_REQUIRED, windows.ERROR_SUCCESS_REBOOT_INITIATED:
		return nil
	case windows.ERROR_INSTALL_USEREXIT:
		return errors.New("the installation was cancelled")
	case windows.ERROR_INSTALL_ALREADY_RUNNING:
		return errors.New("Windows is installing something else; try again when it's done")
	default:
		return fmt.Errorf("Windows Installer stopped with error %d; its log is %s", code, log)
	}
}

func unpackApp(context.Context, string, string) (string, error) {
	return "", errors.New("not a Windows download")
}

var (
	wintrust          = windows.NewLazySystemDLL("wintrust.dll")
	procProviderData  = wintrust.NewProc("WTHelperProvDataFromStateData")
	procSignerInChain = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	procCertInChain   = wintrust.NewProc("WTHelperGetProvCertFromChain")
)

// verifySigner accepts only a file with a valid signature by this project.
func verifySigner(_ context.Context, file string) error {
	signer, issuer, err := signedBy(file)
	if err != nil {
		return fmt.Errorf("the download's signature isn't valid: %w", err)
	}
	if signer != winSigner || !strings.HasPrefix(issuer, winIssuer) {
		return fmt.Errorf("the download is signed by %q, not by k8s-buddy's developer", signer)
	}
	return nil
}

// signedBy checks a file's signature the way Windows does and says who made it.
func signedBy(file string) (signer, issuer string, err error) {
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return "", "", err
	}
	info := &windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name}
	data := &windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(info), StateAction: windows.WTD_STATEACTION_VERIFY,
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	}()
	if err != nil {
		return "", "", err
	}
	prov, _, _ := procProviderData.Call(uintptr(data.StateData))
	if prov == 0 {
		return "", "", errors.New("no signer")
	}
	sgnr, _, _ := procSignerInChain.Call(prov, 0, 0, 0)
	if sgnr == 0 {
		return "", "", errors.New("no signer")
	}
	cert, _, _ := procCertInChain.Call(sgnr, 0)
	if cert == 0 {
		return "", "", errors.New("no signer")
	}
	// The start of CRYPT_PROVIDER_CERT. Windows owns it until the state is closed.
	c := *(**struct {
		size uint32
		cert *windows.CertContext
	})(unsafe.Pointer(&cert))
	text := func(flags uint32) string {
		buf := make([]uint16, 256)
		windows.CertGetNameString(c.cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, flags, nil, &buf[0], uint32(len(buf)))
		return windows.UTF16ToString(buf)
	}
	return text(0), text(windows.CERT_NAME_ISSUER_FLAG), nil
}
