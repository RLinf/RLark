package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
)

func TestAddonCatalogExposesHostMacvlans(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &Gateway{}
	router := gin.New()
	router.GET("/api/v1/addons", g.listAddonCatalog)
	router.GET("/api/v1/addons/:name", g.getAddonCatalog)
	for _, path := range []string{"/api/v1/addons", "/api/v1/addons/embodied-runtime-device-plugin"} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK {
				t.Fatal(response.Code, response.Body.String())
			}
			var body struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			var items []addons.AddonMeta
			if path == "/api/v1/addons" {
				if err := json.Unmarshal(body.Data, &items); err != nil {
					t.Fatal(err)
				}
			} else {
				var item addons.AddonMeta
				if err := json.Unmarshal(body.Data, &item); err != nil {
					t.Fatal(err)
				}
				items = append(items, item)
			}
			for _, item := range items {
				if item.Name != "embodied-runtime-device-plugin" {
					continue
				}
				if item.DisplayName != "具身运行时设备插件" {
					t.Fatal("component display name changed", item.DisplayName)
				}
				var names []string
				for _, p := range item.Parameters {
					names = append(names, p.Name)
				}
				want := []string{"deviceCount", "rosEnabled", "cameraEnabled", "ros2Enabled", "webhookEnabled", "robots", "macvlans", "hostMacvlans", "nodeOverrides", "chartValues", "image", "cameraImage", "rosImage", "rendererImage", "robotTolerationKey", "nodeSelector"}
				if !reflect.DeepEqual(names, want) {
					t.Fatalf("parameter display order = %v, want %v", names, want)
				}
				for _, p := range item.Parameters {
					if p.Required {
						t.Fatalf("parameter %s must be optional", p.Name)
					}
					switch p.Name {
					case "rosEnabled", "cameraEnabled", "ros2Enabled", "webhookEnabled":
						if p.Type != addons.ParamTypeEnum || p.Default != "false" || !reflect.DeepEqual(p.Options, []string{"true", "false"}) {
							t.Fatalf("invalid optional switch: %+v", p)
						}
					case "chartValues":
						if p.Type != addons.ParamTypeText || p.DisplayName != "高级配置（YAML）" {
							t.Fatal("advanced values must be a textarea")
						}
					}
				}
				for _, p := range item.Parameters {
					if p.Name == "hostMacvlans" && p.Type == addons.ParamTypeText && p.DisplayName == "宿主 macvlan 配置" {
						return
					}
				}
			}
			t.Fatal("hostMacvlans textarea metadata missing")
		})
	}
}
