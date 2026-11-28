package cache

// All Relay cache keys share a versioned prefix. No runtime keys are defined.
const keyPrefix = "msr:v1:"

func GroupIDKey(id string) string     { return keyPrefix + "group:id:" + id }
func GroupNameKey(name string) string { return keyPrefix + "group:name:" + name }
func RouteKey(groupID string) string  { return keyPrefix + "route:" + groupID }
