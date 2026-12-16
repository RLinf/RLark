// Package resourcequery defines storage-independent legacy list filters.
// Core snapshot APIs validate the supported fields before applying these filters.
package resourcequery

type ListOptions struct {
	Namespace     string          `json:"namespace,omitempty"`
	FieldSelector []FieldSelector `json:"fields,omitempty"`
	LabelSelector []LabelSelector `json:"labels,omitempty"`
	TagSelector   []TagSelector   `json:"tags,omitempty"`
	OrderBy       []string        `json:"order,omitempty"`
	Limit         int             `json:"limit"`
	Offset        int             `json:"offset,omitempty"`
}
type FieldSelector struct {
	Path  string `json:"path"`
	Op    string `json:"op"`
	Value string `json:"value"`
}
type LabelSelector struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Value string `json:"value"`
}
type TagSelector struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
