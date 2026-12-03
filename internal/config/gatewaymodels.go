package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// GatewayModelFields are the fields of a [gateway.<name>.models."<model>"]
// table.
var GatewayModelFields = []string{"is", "cost"}

// SetGatewayModel sets what one model a gateway lists is ("is") or what
// it costs ("cost") in config.toml, keeping everything else as it was. An
// empty value takes the setting out, and the model's table with it once
// it holds nothing. The model name may hold dots ("deepseek-v4.1-flash");
// it is written quoted.
func SetGatewayModel(paths Paths, gateway, model, field, value string) error {
	value = strings.TrimSpace(value)
	if !slices.Contains(GatewayModelFields, field) {
		return fmt.Errorf("a gateway model's settings are %s", strings.Join(GatewayModelFields, " and "))
	}
	if model == "" || plain(model) != model || len(model) > 200 {
		return fmt.Errorf("%q isn't a model name as the gateway lists it", model)
	}
	if plain(value) != value || len(value) > 200 {
		return fmt.Errorf("%s: a short value, without control characters", field)
	}
	if field == "cost" && value != "" && !slices.Contains(GatewayModelCosts, value) {
		return fmt.Errorf("cost is one of %s", strings.Join(GatewayModelCosts, ", "))
	}
	table := []string{"gateway", gateway, "models", model}
	key := append(append([]string(nil), table...), field)
	return withLock(paths.Config, func() error {
		f, err := Load(paths.Config)
		if err != nil {
			return err
		}
		if !f.Exists {
			return fmt.Errorf("there is no config.toml yet, so no gateway %s", gateway)
		}
		if _, ok := f.Config.Gateway[gateway]; !ok {
			return fmt.Errorf("config.toml has no gateway called %s", gateway)
		}
		doc := f.Raw
		if value == "" {
			doc, _, err = removeValueAt(doc, key)
			if err != nil {
				return err
			}
			if after, err := Parse(paths.Config, doc); err == nil {
				if m, ok := after.Config.Gateway[gateway].Models[model]; ok && m == (GatewayModel{}) {
					if out, ok, err := removeTableAt(doc, table); err == nil && ok {
						doc = out
					}
				}
			}
		} else if doc, err = setValueAt(doc, key, quote(value)); err != nil {
			return err
		}
		if string(doc) == string(f.Raw) {
			return nil
		}
		if _, err := Parse(paths.Config, doc); err != nil {
			return err
		}
		return statefile.WriteFile(paths.Config, doc)
	})
}
