package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	ca "github.com/rlinf/rlark/apps/rlark-gateway/pkg/clusteraccess"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type accessInput struct {
	UID        string  `json:"expectedClusterUID"`
	ID         string  `json:"expectedProfileID"`
	Revision   *int64  `json:"expectedRevision"`
	Mode       ca.Mode `json:"mode"`
	Provider   string  `json:"provider"`
	Credential *struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	} `json:"credential"`
}

func readAccessInput(c *gin.Context, action string) (accessInput, error) {
	var in accessInput
	if action == "delete" {
		rev, err := strconv.ParseInt(c.Query("expectedRevision"), 10, 64)
		if err != nil {
			return in, ca.ErrInvalid
		}
		in.UID = c.Query("expectedClusterUID")
		in.ID = c.Query("expectedProfileID")
		in.Revision = &rev
	} else {
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			return in, ca.ErrInvalid
		}
	}
	if in.UID == "" || in.Revision == nil || *in.Revision < 0 {
		return in, ca.ErrInvalid
	}
	if action == "credential" {
		if in.Provider != "kubernetes" || in.Credential == nil || in.Credential.Type != "kubeconfig" || in.Credential.Content == "" {
			return in, ca.ErrInvalid
		}
	} else if in.Credential != nil || in.Provider != "" {
		return in, ca.ErrInvalid
	}
	if action == "mode" {
		if in.Mode != ca.Relay && in.Mode != ca.Direct {
			return in, ca.ErrInvalid
		}
	} else if in.Mode != "" {
		return in, ca.ErrInvalid
	}
	return in, nil
}

func accessError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ca.ErrPermission):
		respondError(c, 422, CodeInvalidRequest, "Kubernetes credentials or permissions rejected")
	case errors.Is(err, ca.ErrTargetUnavailable):
		respondError(c, 502, CodeUpstreamUnavailable, "target Kubernetes API unavailable or timed out")
	case errors.Is(err, ca.ErrConflict):
		respondError(c, 409, CodeResourceConflict, "cluster access target or revision changed")
	case errors.Is(err, ca.ErrInvalid):
		respondError(c, 400, CodeInvalidRequest, "invalid access request, kubeconfig or endpoint policy")
	default:
		respondError(c, 503, CodeUpstreamUnavailable, "cluster access unavailable")
	}
}

func clusterBinding(cl *v1.Cluster) ca.Binding {
	return ca.Binding{Name: cl.Name, UID: string(cl.UID), Namespace: cl.Spec.AgentNamespace}
}

func (g *Gateway) clusterForAgent(ctx context.Context, ns string) (*v1.Cluster, error) {
	list, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, meta.ListOptions{})
	if err != nil {
		return nil, err
	}
	var found *v1.Cluster
	for i := range list.Items {
		cl := &list.Items[i]
		if cl.Spec.AgentNamespace != ns {
			continue
		}
		if found != nil || cl.DeletionTimestamp != nil || cl.Spec.Delisted || cl.Status.Phase == v1.ClusterDelisted {
			return nil, ca.ErrConflict
		}
		found = cl
	}
	return found, nil
}

func (g *Gateway) accessNamespaces(ctx context.Context, b ca.Binding) ([]string, error) {
	pods, err := g.kubeClient.RlinfV1alpha1().Pods(b.Namespace).List(ctx, meta.ListOptions{})
	if err != nil {
		return nil, err
	}
	var namespaces []string
	checked := map[string]bool{}
	for i := range pods.Items {
		p := &pods.Items[i]
		ns := p.Spec.PodNamespace
		if ns == "" || checked[ns] || p.DeletionTimestamp != nil || p.Labels[v1.PodLabelAgentScope] != b.Namespace || p.Labels[v1.PodLabelLocalPodUID] == "" {
			continue
		}
		namespaces = append(namespaces, ns)
		checked[ns] = true
	}
	if len(checked) == 0 {
		return nil, ca.ErrConflict
	}
	return namespaces, nil
}

func (g *Gateway) manageAccess(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		request := ca.WithAuditIdentity(c.Request.Context(), c.GetString(authSubjectKey), log.RequestIDFromContext(c.Request.Context()))
		ctx, cancel := context.WithTimeout(request, 10*time.Second)
		defer cancel()
		var p ca.Profile
		defer func() {
			result := accessResult(c.Writer.Status())
			if result != "denied" {
				g.observeAccess(request, action, p, "", "", result)
			}
		}()
		if g.clusterAccess == nil {
			accessError(c, nil)
			return
		}
		clusters := g.kubeClient.RlinfV1alpha1().Clusters()
		cl, err := clusters.Get(ctx, c.Param("cluster_id"), meta.GetOptions{})
		if apierrors.IsNotFound(err) {
			respondError(c, 404, CodeResourceNotFound, "cluster not found")
			return
		}
		if err != nil {
			accessError(c, err)
			return
		}
		b := clusterBinding(cl)
		if b.UID == "" {
			accessError(c, ca.ErrConflict)
			return
		}
		p, err = g.clusterAccess.Lookup(ctx, b.UID)
		if err != nil {
			accessError(c, err)
			return
		}
		if p.ID == "" {
			p = ca.Profile{Binding: b, Mode: ca.Relay}
		}
		status := 200
		if action != "get" {
			in, err := readAccessInput(c, action)
			if err != nil {
				accessError(c, err)
				return
			}
			if in.UID != b.UID || (p.ID != "" || action != "delete") && (p.ID != in.ID || p.Revision != *in.Revision) {
				accessError(c, ca.ErrConflict)
				return
			}
			if action == "delete" {
				if err := g.clusterAccess.Delete(ctx, p); err != nil {
					accessError(c, err)
					return
				}
				g.accessService.Invalidate(p)
				c.Status(204)
				return
			}
			mode := p.Mode
			if action == "mode" {
				mode = in.Mode
			}
			var data []byte
			if action == "credential" {
				data = []byte(in.Credential.Content)
				if p.ID == "" {
					status = 201
				}
			}
			if action != "mode" || mode == ca.Direct {
				current, err := g.clusterForAgent(ctx, b.Namespace)
				if err != nil {
					accessError(c, err)
					return
				}
				if p.Binding != b || b.Namespace == "" || current == nil || clusterBinding(current) != b || current.Spec.EffectiveManagementMode() != v1.ClusterManagementModeClusterAgent {
					accessError(c, ca.ErrConflict)
					return
				}
				candidate := data
				if candidate == nil {
					if p.ID == "" {
						accessError(c, ca.ErrConflict)
						return
					}
					candidate, err = g.clusterAccess.Credential(ctx, p)
					if err != nil {
						accessError(c, err)
						return
					}
				}
				var namespaces []string
				if mode == ca.Direct || action == "test" {
					namespaces, err = g.accessNamespaces(ctx, b)
					if err != nil {
						accessError(c, err)
						return
					}
				}
				remote, stop := context.WithTimeout(request, 20*time.Second)
				defer stop()
				client, err := ca.NewClient(remote, candidate, g.config.ClusterAccessEndpoints)
				if err != nil {
					accessError(c, err)
					return
				}
				defer client.Close()
				for _, ns := range namespaces {
					if err = client.Test(remote, ns); err != nil {
						accessError(c, err)
						return
					}
				}
			}
			if action != "test" {
				commit, finish := context.WithTimeout(request, 10*time.Second)
				defer finish()
				latest, err := clusters.Get(commit, b.Name, meta.GetOptions{})
				if err != nil {
					accessError(c, err)
					return
				}
				if clusterBinding(latest) != b || mode == ca.Direct && (latest.Spec.Delisted || latest.DeletionTimestamp != nil || latest.Spec.EffectiveManagementMode() != v1.ClusterManagementModeClusterAgent) {
					accessError(c, ca.ErrConflict)
					return
				}
				previous := p
				p, err = g.clusterAccess.Save(commit, p, mode, data)
				if err == nil && p != previous {
					g.accessService.Invalidate(previous)
				}
				if err != nil {
					accessError(c, err)
					return
				}
			}
		}
		out := gin.H{"clusterID": b.Name, "clusterUID": b.UID, "configured": p.ID != "", "mode": p.Mode, "provider": "kubernetes", "revision": p.Revision, "credentialConfigured": p.ID != "", "directOperations": []string{"pod.logs", "pod.terminal"}}
		if p.ID != "" {
			out["profileID"] = p.ID
			out["credentialType"] = "kubeconfig"
		}
		if action == "test" {
			out["testedAt"] = time.Now().UTC()
			out["result"] = "passed"
		}
		c.JSON(status, gin.H{"success": true, "data": out})
	}
}
