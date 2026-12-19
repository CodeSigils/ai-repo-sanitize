package sanitize

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type inventoryRef struct {
	Name, ObjectID, ObjectType, SymbolicTarget string
}

type repositoryInventory struct {
	ObjectFormat, HeadRef, HeadObject string
	Detached, Unborn, Shallow         bool
	Refs                              []inventoryRef
}

func inventoryGit(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"--no-replace-objects", "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL=")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func inspectRepository(dir string) (repositoryInventory, error) {
	var inventory repositoryInventory
	format, err := inventoryGit(dir, "rev-parse", "--show-object-format=storage")
	if err != nil {
		return inventory, err
	}
	inventory.ObjectFormat = strings.TrimSpace(string(format))
	if inventory.ObjectFormat != "sha1" && inventory.ObjectFormat != "sha256" {
		return inventory, fmt.Errorf("unsupported object format %q", inventory.ObjectFormat)
	}
	depth, err := inventoryGit(dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return inventory, err
	}
	switch strings.TrimSpace(string(depth)) {
	case "true":
		inventory.Shallow = true
	case "false":
	default:
		return inventory, fmt.Errorf("invalid shallow repository response")
	}
	refs, err := inventoryGit(dir, "for-each-ref", "--sort=refname", "--format=%(refname)%00%(objectname)%00%(objecttype)%00%(symref)")
	if err != nil {
		return inventory, err
	}
	for _, line := range bytes.Split(bytes.TrimSuffix(refs, []byte{'\n'}), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		fields := bytes.Split(line, []byte{0})
		if len(fields) != 4 || len(fields[0]) == 0 || len(fields[1]) == 0 || len(fields[2]) == 0 {
			return inventory, fmt.Errorf("invalid ref inventory record")
		}
		inventory.Refs = append(inventory.Refs, inventoryRef{string(fields[0]), string(fields[1]), string(fields[2]), string(fields[3])})
	}
	head, err := inventoryGit(dir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return inventory, err
		}
		inventory.Detached = true
	} else {
		inventory.HeadRef = strings.TrimSpace(string(head))
	}
	object, err := inventoryGit(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if inventory.Detached {
			return inventory, fmt.Errorf("detached HEAD is not a commit: %w", err)
		}
		_, refErr := inventoryGit(dir, "show-ref", "--verify", "--quiet", inventory.HeadRef)
		var exit *exec.ExitError
		if refErr == nil || !errors.As(refErr, &exit) || exit.ExitCode() != 1 {
			return inventory, fmt.Errorf("HEAD does not resolve to a commit: %w", err)
		}
		inventory.Unborn = true
	} else {
		inventory.HeadObject = strings.TrimSpace(string(object))
	}
	return inventory, nil
}
