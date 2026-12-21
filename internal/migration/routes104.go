package migration

import (
	"cmp"
	"errors"
	"slices"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
)

func StageRoutes104(archive, dest string, password []byte) (Inventory104, error) {
	return stageRoutes104(archive, dest, password, nil)
}

func StageInitial104(archive, dest string, password []byte, prepare func(string, model.Profile) error) (Inventory104, error) {
	if prepare == nil {
		return Inventory104{}, ErrSnapshot
	}
	return stageRoutes104(archive, dest, password, prepare)
}

func stageRoutes104(archive, dest string, password []byte, prepare func(string, model.Profile) error) (Inventory104, error) {
	return stage104(archive, dest, password, func(stage string, files map[string][]byte, _ backup.Bundle) (Inventory104, error) {
		return writeProfile104(stage, files, withRoutes104, prepare, nil)
	})
}

func action104(t model.Target) (model.RouteAction, error) {
	var a model.RouteAction
	switch t.Type {
	case model.TargetDirect:
		a.Kind = "DIRECT"
	case model.TargetReject:
		a.Kind = "BLOCK"
	case model.TargetServer:
		a.Kind = "SERVER"
	case model.TargetGroup:
		a.Kind = "GROUP"
	default:
		return a, ErrSnapshot
	}
	if (t.ID != "") != (a.Kind == "SERVER" || a.Kind == "GROUP") {
		return a, ErrSnapshot
	}
	a.TargetID = t.ID
	return a, nil
}

func addRoutes104(old Staged, p *model.Profile, providers map[string]string) error {
	def, err := action104(old.State.Settings.DefaultPolicy)
	if err != nil {
		return ErrSnapshot
	}
	p.DefaultAction = def
	if def.Kind == "SERVER" || def.Kind == "GROUP" {
		p.DefaultFailover = &model.FailurePolicy{Kind: "BLOCK"}
	}
	routes := slices.Clone(old.State.Routes)
	slices.SortFunc(routes, func(a, b model.Route) int {
		if a.Order != b.Order {
			return cmp.Compare(a.Order, b.Order)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for i, r := range routes {
		if !old.public104(r.ID) || !old.public104(r.Name) {
			return ErrSnapshot
		}
		a, err := action104(r.Target)
		if err != nil {
			return ErrSnapshot
		}
		fail := "BLOCK"
		switch r.OnUnavailable {
		case "", "block":
		case "direct":
			fail = "DIRECT"
		default:
			return ErrSnapshot
		}
		c, err := conditions104(r, old.State.Settings.GeodataAdditions, providers)
		if err != nil {
			return ErrSnapshot
		}
		for _, v := range c.Children {
			if !old.public104(v.Value) {
				return ErrSnapshot
			}
		}
		if !old.public104(c.Value) {
			return ErrSnapshot
		}
		p.Rules = append(p.Rules, model.Rule{ID: r.ID, Name: r.Name, Priority: i + 1, Enabled: r.Enabled, Condition: c, Action: a, Failure: model.FailurePolicy{Kind: fail}})
	}
	return nil
}

var ErrGeo104 = errors.New("required migration categories unavailable")

func LegacyCategoryRules104() (model.Profile, error) {
	old, err := collect104("/etc/wellboard")
	if err != nil {
		return model.Profile{}, err
	}
	var p model.Profile
	for _, route := range old.State.Routes {
		if !route.Enabled {
			continue
		}
		for _, cond := range route.Conditions {
			if cond.Type != model.CondGeoIP && cond.Type != model.CondGeosite {
				continue
			}
			op := string(cond.Type)
			if !model.ValidID(cond.Value) {
				return model.Profile{}, ErrGeo104
			}
			p.Rules = append(p.Rules, model.Rule{Enabled: true, Condition: &model.Condition{Op: op, Value: cond.Value}})
		}
	}
	return p, nil
}
