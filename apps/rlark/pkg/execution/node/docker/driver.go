package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
)

const ownerLabel = "execution.rlark.io/owner"
const groupLabel = "execution.rlark.io/group"
const digestLabel = "execution.rlark.io/config"

// Driver preserves exited containers as durable terminal evidence until explicit
// cleanup. Container names and ownership tokens fence resource and run identity.
// A trusted local Engine is required; Docker administrator access can defeat
// container isolation and is outside the tenant authorization boundary.
type Driver struct {
	Engine     Engine
	OwnerToken string
	Authorize  func(context.Context, *api.UniversalPod) error
}

func (d *Driver) authorize(ctx context.Context, p *api.UniversalPod) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.Authorize != nil {
		return d.Authorize(ctx, p)
	}
	return nil
}

func containerName(p *api.UniversalPod, member string) string {
	sum := sha256.Sum256([]byte(string(p.UID) + "\x00" + p.Spec.Execution.ID + "\x00" + member))
	return "rlark-" + hex.EncodeToString(sum[:])
}

func (d *Driver) owner(p *api.UniversalPod) string {
	sum := sha256.Sum256([]byte(d.OwnerToken + "\x00" + p.Spec.Node.TenantID + "\x00" + p.Spec.Node.NodeUID + "\x00" + string(p.UID) + "\x00" + p.Spec.Execution.ID))
	return hex.EncodeToString(sum[:])
}

func group(p *api.UniversalPod) string {
	sum := sha256.Sum256([]byte(p.Spec.Node.TenantID + "\x00" + p.Spec.Node.NodeUID + "\x00" + string(p.UID) + "\x00" + p.Spec.Execution.ID))
	return hex.EncodeToString(sum[:])
}

func notFound(err error) bool {
	var e *HTTPError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// ValidateTemplate rejects fields outside the initial local container subset.
// This is a preview capability boundary, not a permanent Docker restriction.
func ValidateTemplate(template corev1.PodTemplateSpec) error {
	s := template.Spec
	if s.RestartPolicy != "" && s.RestartPolicy != corev1.RestartPolicyNever {
		return fmt.Errorf("docker preview requires restartPolicy Never")
	}
	if len(s.Containers) == 0 {
		return fmt.Errorf("docker container group requires containers")
	}
	if a := s.Affinity; a != nil && (a.PodAffinity != nil || a.PodAntiAffinity != nil ||
		(a.NodeAffinity != nil && len(a.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution) > 0)) {
		return fmt.Errorf("docker preview supports only required node affinity")
	}
	allowed := corev1.PodSpec{Containers: s.Containers, NodeName: s.NodeName, NodeSelector: s.NodeSelector, Affinity: s.Affinity, RestartPolicy: s.RestartPolicy}
	if !reflect.DeepEqual(s, allowed) {
		return fmt.Errorf("docker preview does not support this Pod template field combination")
	}
	seen := map[string]bool{}
	for _, c := range s.Containers {
		if c.ImagePullPolicy != "" && c.ImagePullPolicy != corev1.PullNever && c.ImagePullPolicy != corev1.PullIfNotPresent {
			return fmt.Errorf("docker preview requires preloaded images; Always pull is unsupported")
		}
		if c.Name == "" || c.Image == "" || seen[c.Name] {
			return fmt.Errorf("unique container names and images required")
		}
		seen[c.Name] = true
		allowed := corev1.Container{Name: c.Name, Image: c.Image, Command: c.Command, Args: c.Args, Env: c.Env, WorkingDir: c.WorkingDir, ImagePullPolicy: c.ImagePullPolicy, TerminationMessagePath: c.TerminationMessagePath, TerminationMessagePolicy: c.TerminationMessagePolicy}
		if !reflect.DeepEqual(c, allowed) {
			return fmt.Errorf("docker preview does not support requested container capabilities")
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil {
				return fmt.Errorf("docker preview does not support env valueFrom")
			}
		}
	}
	return nil
}

// Reconcile operates only on deterministic, secret-token-owned members. Missing
// active containers are created; stopped targets are removed and re-observed.
func (d *Driver) Reconcile(ctx context.Context, p *api.UniversalPod) (api.UniversalPodObservation, error) {
	if p == nil {
		return api.UniversalPodObservation{}, fmt.Errorf("UniversalPod required")
	}
	o := api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, Phase: api.PodPhase("Pending")}
	if d.Engine == nil || d.OwnerToken == "" {
		return o, fmt.Errorf("docker Driver requires Engine and persisted ownership token")
	}
	if err := universalpod.Validate(p); err != nil {
		return o, err
	}
	if p.Spec.Execution.Stopped {
		for _, member := range p.Spec.Template.Spec.Containers {
			container, err := d.Engine.Inspect(ctx, containerName(p, member.Name))
			if err != nil && !notFound(err) {
				return o, err
			}
			if err == nil && container.Config.Labels[ownerLabel] != d.owner(p) {
				return o, fmt.Errorf("docker cleanup ownership conflict")
			}
		}
		// Inventory includes removed template members and partially completed
		// creates. Cleanup never depends on the latest desired member list.
		ids, err := d.Engine.ListOwned(ctx, group(p))
		if err != nil {
			return o, err
		}
		for _, id := range ids {
			container, err := d.Engine.Inspect(ctx, id)
			if notFound(err) {
				continue
			}
			if err != nil {
				return o, err
			}
			if container.Config.Labels[ownerLabel] != d.owner(p) {
				return o, fmt.Errorf("docker inventory ownership conflict")
			}
			if err := d.authorize(ctx, p); err != nil {
				return o, err
			}
			if err := d.Engine.Remove(ctx, container.ID); err != nil && !notFound(err) {
				return o, err
			}
		}
		remaining, err := d.Engine.ListOwned(ctx, group(p))
		if err != nil {
			return o, err
		}
		if len(remaining) != 0 {
			return o, fmt.Errorf("docker cleanup still in progress")
		}
		o.Absent, o.Phase = true, api.PodPhaseSucceeded
		return o, nil
	}
	if !p.DeletionTimestamp.IsZero() {
		return o, fmt.Errorf("deleting UniversalPod awaits stopped intent")
	}
	if err := ValidateTemplate(p.Spec.Template); err != nil {
		o.Phase, o.Reason, o.Message = api.PodPhaseUnknown, "UnsupportedDockerTemplate", err.Error()
		return o, nil
	}
	desiredNames := make(map[string]bool, len(p.Spec.Template.Spec.Containers))
	for _, member := range p.Spec.Template.Spec.Containers {
		desiredNames["/"+containerName(p, member.Name)] = true
	}
	ids, err := d.Engine.ListOwned(ctx, group(p))
	if err != nil {
		return o, err
	}
	for _, id := range ids {
		container, err := d.Engine.Inspect(ctx, id)
		if notFound(err) {
			continue
		}
		if err != nil {
			return o, err
		}
		if container.Config.Labels[ownerLabel] != d.owner(p) {
			return o, fmt.Errorf("docker inventory ownership conflict")
		}
		if !desiredNames[container.Name] {
			o.Phase, o.Reason, o.Message = api.PodPhaseUnknown, "DockerConfigurationConflict", "Stop and start a new run to change container membership"
			return o, nil
		}
	}
	// Inspect the entire group before any create or start. A later member's
	// conflict must also block earlier members, including interrupted creates.
	type memberPlan struct {
		member, name string
		config       ContainerConfig
		current      *Container
	}
	plans := make([]memberPlan, 0, len(p.Spec.Template.Spec.Containers))
	configurationConflict := false
	var terminalMembers map[string]api.UniversalPodMember
	if universalpod.TerminalRun(p) {
		previous := p.Status.Observation
		terminalMembers = make(map[string]api.UniversalPodMember, len(previous.Members))
		for _, m := range previous.Members {
			terminalMembers[m.Name] = m
		}
		if len(terminalMembers) == 0 || len(terminalMembers) != len(previous.Members) {
			return o, fmt.Errorf("invalid terminal Docker member evidence")
		}
	}
	for _, member := range p.Spec.Template.Spec.Containers {
		name := containerName(p, member.Name)
		current, err := d.Engine.Inspect(ctx, name)
		if notFound(err) {
			current = nil
		} else if err != nil {
			return o, err
		}
		if terminalMembers != nil {
			recorded, found := terminalMembers[member.Name]
			// A conflicting update can add members that never ran. Only their
			// continued absence is consistent with the recorded terminal group.
			if !found && current == nil && p.Status.Observation.Reason == "TerminalConfigurationConflict" {
				continue
			}
			if !found || current == nil || current.ID != recorded.ID || current.State.Status != "exited" || recorded.ExitCode == nil || *recorded.ExitCode != current.State.ExitCode {
				return o, fmt.Errorf("terminal Docker evidence changed; explicit cleanup and new execution required")
			}
			delete(terminalMembers, member.Name)
		}
		if current != nil && current.Config.Labels[ownerLabel] != d.owner(p) {
			return o, fmt.Errorf("docker container ownership conflict")
		}
		config := ContainerConfig{Image: member.Image, Entrypoint: member.Command, Cmd: member.Args, WorkingDir: member.WorkingDir, Labels: map[string]string{ownerLabel: d.owner(p), groupLabel: group(p)}}
		for _, e := range member.Env {
			config.Env = append(config.Env, e.Name+"="+e.Value)
		}
		data, marshalErr := json.Marshal(config)
		if marshalErr != nil {
			return o, marshalErr
		}
		sum := sha256.Sum256(data)
		config.Labels[digestLabel] = hex.EncodeToString(sum[:])
		changed := current != nil && current.Config.Labels[digestLabel] != config.Labels[digestLabel]
		if changed {
			// Inspect and force-remove cannot be atomic. Even a running member
			// may have exited by the time removal reaches Docker. Only stopped
			// intent permits discarding the original run's evidence.
			configurationConflict = true
		}
		plans = append(plans, memberPlan{member: member.Name, name: name, config: config, current: current})
	}
	if len(terminalMembers) != 0 {
		return o, fmt.Errorf("recorded terminal Docker member missing from template")
	}
	allExited, failed, allRunning := true, false, true
	for _, plan := range plans {
		current := plan.current
		if configurationConflict {
			// Report only existing members, preserving their original exits.
			if current == nil {
				continue
			}
		} else if current == nil {
			if err := d.authorize(ctx, p); err != nil {
				return o, err
			}
			id, createErr := d.Engine.Create(ctx, plan.name, plan.config)
			if notFound(createErr) {
				o.Phase, o.Reason, o.Message = api.PodPhaseUnknown, "LocalImageMissing", "Preload the requested image on the Docker node"
				return o, nil
			}
			if createErr != nil {
				return o, createErr
			}
			if err := d.authorize(ctx, p); err != nil {
				return o, err
			}
			if err = d.Engine.Start(ctx, id); err != nil {
				return o, err
			}
			current, err = d.Engine.Inspect(ctx, id)
			if err != nil {
				return o, err
			}
		} else if current.State.Status == "created" {
			if err := d.authorize(ctx, p); err != nil {
				return o, err
			}
			if err = d.Engine.Start(ctx, current.ID); err != nil {
				return o, err
			}
			current, err = d.Engine.Inspect(ctx, current.ID)
			if err != nil {
				return o, err
			}
		}
		m := api.UniversalPodMember{ID: current.ID, Name: plan.member, Role: "container", Phase: api.PodPhase("Pending")}
		if current.State.Running {
			m.Phase = api.PodPhase("Running")
			allExited = false
		} else if current.State.Status == "exited" {
			allRunning = false
			exit := current.State.ExitCode
			m.ExitCode = &exit
			m.Phase = api.PodPhase("Succeeded")
			if exit != 0 {
				m.Phase = api.PodPhase("Failed")
				failed = true
			}
		} else {
			allExited = false
			allRunning = false
		}
		o.Members = append(o.Members, m)
	}
	if allExited {
		o.Terminal = true
		o.Phase = api.PodPhase("Succeeded")
		if failed {
			o.Phase = api.PodPhase("Failed")
		}
	} else if allRunning {
		o.Phase = api.PodPhase("Running")
	}
	if configurationConflict {
		o.Reason = "DockerConfigurationConflict"
		if o.Terminal {
			o.Reason = "TerminalConfigurationConflict"
		} else {
			o.Phase = api.PodPhaseUnknown
		}
		o.Message = "A container uses an earlier configuration; stop and start a new run to apply changes"
	}
	return o, nil
}
