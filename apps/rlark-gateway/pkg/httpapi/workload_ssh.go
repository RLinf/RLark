package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/gin-gonic/gin"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"golang.org/x/crypto/ssh"
)

// A key may survive an edit in its original template. Moving it to another
// role or copying it into a new workload requires current directory authority.
type templateKey struct{ job, task, material string }

func workloadSSHKeys(resource string, body []byte) (map[templateKey]bool, error) {
	keys := make(map[templateKey]bool)
	if len(body) == 0 {
		return keys, nil
	}
	add := func(job, task, value string) {
		for _, line := range strings.Split(value, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				keys[templateKey{job, task, line}] = true
			}
		}
	}
	readTask := func(job, task string, spec v1.TaskSpec) error {
		for _, env := range spec.Environments {
			if env.Type != "rlinf.io/ssh" || env.Version != "v1" {
				continue
			}
			var params struct {
				AuthorizedKeys []string `json:"authorizedKeys"`
			}
			if len(env.Parameters.Raw) == 0 {
				continue
			}
			if err := json.Unmarshal(env.Parameters.Raw, &params); err != nil {
				return fmt.Errorf("invalid SSH environment in task %q", task)
			}
			for _, raw := range params.AuthorizedKeys {
				add(job, task, raw)
			}
		}
		return nil
	}
	readJob := func(name string, spec v1.JobSpec) error {
		add(name, "", spec.SSHPublicKey)
		for _, t := range spec.Tasks {
			if err := readTask(name, t.Name, t.TaskSpec); err != nil {
				return err
			}
		}
		return nil
	}
	switch resource {
	case "jobs":
		var job v1.Job
		if err := json.Unmarshal(body, &job); err != nil {
			return nil, err
		}
		return keys, readJob("", job.Spec)
	case "tasks":
		var task v1.Task
		if err := json.Unmarshal(body, &task); err != nil {
			return nil, err
		}
		return keys, readTask("", "", task.Spec)
	case "workflows":
		var wf v1.Workflow
		if err := json.Unmarshal(body, &wf); err != nil {
			return nil, err
		}
		for _, tmpl := range wf.Spec.JobTemplates {
			if err := readJob(tmpl.Name, tmpl.Spec); err != nil {
				return nil, err
			}
		}
	}
	return keys, nil
}

func sshKeyMaterial(line string) (string, error) {
	raw, err := security.NormalizeKey(line)
	if err != nil {
		return "", err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil {
		return "", err
	}
	return string(key.Marshal()), nil
}

func (g *Gateway) validateWorkloadSSH(c *gin.Context, resource, tenantID string, body []byte, stored any, patch bool) bool {
	var previous []byte
	if stored != nil {
		var err error
		previous, err = json.Marshal(stored)
		if err != nil {
			respondError(c, 500, CodeInternalError, "cannot read stored workload")
			return false
		}
		if patch {
			body, err = jsonpatch.MergePatch(previous, body)
			if err != nil {
				respondError(c, 400, CodeInvalidRequestBody, "invalid workload patch")
				return false
			}
		}
	}
	current, err := workloadSSHKeys(resource, body)
	if err != nil {
		respondError(c, 400, CodeInvalidRequestBody, err.Error())
		return false
	}
	if len(current) == 0 {
		return true
	}
	old, err := workloadSSHKeys(resource, previous)
	if err != nil {
		respondError(c, 409, CodeConflict, "cannot verify previous workload SSH configuration")
		return false
	}
	for entry := range old {
		delete(current, entry)
	}
	if len(current) == 0 {
		return true
	}
	catalog, ok := g.sshDirectory(c, tenantID)
	if !ok {
		return false
	}
	valid := make(map[string]bool, len(catalog))
	for _, record := range catalog {
		value, err := sshKeyMaterial(record.PublicKey)
		if err != nil {
			respondError(c, 503, CodeUpstreamUnavailable, "invalid key directory")
			return false
		}
		valid[value] = true
	}
	for entry := range current {
		value, err := sshKeyMaterial(entry.material)
		if err != nil || !valid[value] {
			respondError(c, 400, CodeInvalidArgument, "SSH public key must be registered to your account in the workload tenant")
			return false
		}
	}
	return true
}
