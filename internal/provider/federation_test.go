package provider

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestFederationConfig(t *testing.T) {
	for _, k := range []string{"H3_OIDC_TOKEN", "H3_OIDC_TOKEN_FILE", "H3_SERVICE_ACCOUNT", "H3_FEDERATION_PROVIDER", "H3_SESSION_TTL"} {
		t.Setenv(k, "")
	}
	if _, ok, err := federationConfig(nil, "https://api"); ok || err != nil {
		t.Fatal("no block, no env: off")
	}
	t.Setenv("H3_OIDC_TOKEN", "jwt")
	t.Setenv("H3_SERVICE_ACCOUNT", "sa-env")
	fc, ok, err := federationConfig(nil, "https://api")
	if !ok || err != nil || fc.ServiceAccount != "sa-env" {
		t.Fatalf("env: %+v %v %v", fc, ok, err)
	}
	if tok, _ := fc.Token(); tok != "jwt" {
		t.Fatal("token")
	}
	m := &OIDCModel{ServiceAccount: types.StringValue("sa-block"), ProviderID: types.StringNull(), TokenEnv: types.StringValue("CI_H3"),
		TokenFile: types.StringNull(), TTL: types.Int64Value(1800)}
	t.Setenv("CI_H3", "jwt2")
	fc, ok, err = federationConfig(m, "https://api")
	if !ok || err != nil || fc.ServiceAccount != "sa-block" || fc.TTL != 30*time.Minute {
		t.Fatalf("block: %+v %v", fc, err)
	}
	if tok, _ := fc.Token(); tok != "jwt2" {
		t.Fatal("token_env")
	}
	m.TTL = types.Int64Value(60)
	if _, _, err := federationConfig(m, "https://api"); err == nil {
		t.Fatal("ttl 60 accepted")
	}
}
