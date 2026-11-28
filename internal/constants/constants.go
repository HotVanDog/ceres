package constants

import (
	"path/filepath"
)

const AgentsFolderPath = "agents/"
const DatabaseFolderPath = "database/"
const TasksDirectoryPath = "tasks/"
const LogFilePath = "logs/log.txt"

// ArtifactsFolderName is the subdirectory of an agent's data folder that
// holds uploaded files. Tokens are prefixed and hex encoded so they can be
// used as filenames without an extension.
const (
	ArtifactsFolderName = "artifacts"
	ArtifactTokenPrefix = "f_"
	ArtifactTokenBytes  = 16
)
const WakeupConfigPath = "config/wakeups.toml"
const EndpointsConfigPath = "config/endpoints.toml"
const AppConfigPath = "config/appconfig.toml"

// AgentDatabaseDir is the data folder of one agent: database/<agent name>/.
// Deleting the agent's data means deleting this folder.
func AgentDatabaseDir(agentName string) string {
	return filepath.Join(DatabaseFolderPath, agentName)
}

// AgentMemoriesDBPath is the agent's private memory database (memory_sql tool).
func AgentMemoriesDBPath(agentName string) string {
	return filepath.Join(AgentDatabaseDir(agentName), "memories.db")
}

// AgentPersistentDBPath is the agent's database holding history and wakeups.
func AgentPersistentDBPath(agentName string) string {
	return filepath.Join(AgentDatabaseDir(agentName), "persistent_data.db")
}

// AgentArtifactsDir holds the uploaded files of an agent. The files inside are
// named by their opaque token only, without an extension.
func AgentArtifactsDir(agentName string) string {
	return filepath.Join(AgentDatabaseDir(agentName), ArtifactsFolderName)
}
