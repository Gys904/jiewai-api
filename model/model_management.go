package model

import "context"

type ManagedChannel struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Type   int    `json:"type"`
	Status int    `json:"status"`
}

type ModelManagement struct {
	Channels []ManagedChannel `json:"channels"`
	Models   []ManagedModel   `json:"models"`
	Groups   []ModelGroup     `json:"groups"`
}

func GetModelManagement(ctx context.Context) (ModelManagement, error) {
	channels, err := ListManagedChannels(ctx)
	if err != nil {
		return ModelManagement{}, err
	}
	prices, err := readConfiguredModelPrices(DB.WithContext(ctx))
	if err != nil {
		return ModelManagement{}, err
	}
	groups, err := ListModelGroups(ctx)
	if err != nil {
		return ModelManagement{}, err
	}
	catalog := ModelManagement{
		Channels: make([]ManagedChannel, 0, len(channels)),
		Models:   make([]ManagedModel, 0),
		Groups:   groups,
	}
	names := make(map[string]struct{})
	for _, channel := range channels {
		catalog.Channels = append(catalog.Channels, ManagedChannel{ID: channel.Id, Name: channel.Name, Type: channel.Type, Status: channel.Status})
		models, err := channel.ManagedModels()
		if err != nil {
			return ModelManagement{}, err
		}
		for _, entry := range models {
			_, entry.Priced = prices[modelPriceKey(entry.Upstream, channel.Type)]
			catalog.Models = append(catalog.Models, entry)
			names[entry.Name] = struct{}{}
		}
	}
	for i := range catalog.Groups {
		group := &catalog.Groups[i]
		members := make([]string, 0, len(group.ModelNames))
		for _, name := range group.ModelNames {
			if _, exists := names[name]; exists {
				members = append(members, name)
			}
		}
		group.ModelNames = members
	}
	return catalog, nil
}
