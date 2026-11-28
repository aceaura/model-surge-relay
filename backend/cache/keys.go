package cache

// All Relay cache keys share a versioned prefix. Runtime state never uses Redis.
const keyPrefix = "msr:v2:"

// RoutesKey stores the complete trusted Downstream → Group → Upstream snapshot.
// Every configuration write invalidates this single key.
func RoutesKey() string { return keyPrefix + "routes" }
