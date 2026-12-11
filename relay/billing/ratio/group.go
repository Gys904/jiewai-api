package ratio

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"

	"jiewai-api/common/logger"
)

var groupRatioLock sync.RWMutex
var groupRatios = map[string]groupRatioValue{
	"default": 1,
	"vip":     1,
	"svip":    1,
}

var errInvalidGroupRatio = errors.New("分组倍率须为 JSON 对象，且每个倍率都必须是非负有限数字。")

// Decode each member so null cannot silently become zero, even for repeated keys.
type groupRatioValue float64

func (ratio *groupRatioValue) UnmarshalJSON(data []byte) error {
	literal := string(data)
	value, err := strconv.ParseFloat(literal, 64)
	if err != nil || !(value >= 0) || math.IsInf(value, 0) {
		return errInvalidGroupRatio
	}
	if value == 0 && math.Signbit(value) {
		// A negative number that rounded to zero is not an explicit zero.
		if exponent := strings.IndexAny(literal, "eE"); exponent >= 0 {
			literal = literal[:exponent]
		}
		if strings.Trim(literal, "-0.") != "" {
			return errInvalidGroupRatio
		}
	}
	*ratio = groupRatioValue(value)
	return nil
}

func GroupRatio2JSONString() string {
	groupRatioLock.RLock()
	defer groupRatioLock.RUnlock()
	jsonBytes, err := json.Marshal(groupRatios)
	if err != nil {
		logger.SysError("error marshalling group ratio: " + err.Error())
	}
	return string(jsonBytes)
}

// PrepareGroupRatioUpdate validates without changing the live ratios. The returned
// function publishes the parsed map without exposing it to callers.
func PrepareGroupRatioUpdate(jsonStr string) (publish func(), err error) {
	var ratios map[string]groupRatioValue
	if err := json.Unmarshal([]byte(jsonStr), &ratios); err != nil || ratios == nil {
		return nil, errInvalidGroupRatio
	}
	return func() {
		groupRatioLock.Lock()
		defer groupRatioLock.Unlock()
		groupRatios = ratios
	}, nil
}

func UpdateGroupRatioByJSONString(jsonStr string) error {
	publish, err := PrepareGroupRatioUpdate(jsonStr)
	if err != nil {
		return err
	}
	publish()
	return nil
}

func GroupNames() []string {
	groupRatioLock.RLock()
	defer groupRatioLock.RUnlock()
	names := make([]string, 0, len(groupRatios))
	for name := range groupRatios {
		names = append(names, name)
	}
	return names
}

func GetGroupRatio(name string) float64 {
	groupRatioLock.RLock()
	defer groupRatioLock.RUnlock()
	ratio, ok := groupRatios[name]
	if !ok {
		logger.SysError("group ratio not found: " + name)
		return 1
	}
	return float64(ratio)
}
