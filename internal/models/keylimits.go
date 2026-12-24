package models

// How many keys one account may hold, each kind: far more than the machines and
// scripts of one person need. An account that had more before keeps them.
const (
	MaxSSHKeysPerUser = 50
	MaxAPIKeysPerUser = 50
)
