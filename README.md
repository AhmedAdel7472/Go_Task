# Go-Tasks Distributed Architecture Analysis

This document provides a complete technical analysis of the **Go-Tasks** project.

## Overview

The project implements a **Distributed Master-Slave Architecture** using **Go (Golang)**. It allows a central "Master" node to control and distribute tasks to multiple "Slave" nodes over an HTTP network.

At a high level, the system has two standalone applications:
1. **Master (`my_Master.exe`)**: Listens on port `9080`. It receives commands from the user (via `curl` or Postman) and delegates them to the appropriate Slave(s).
2. **Slave (`my_Slave.exe`)**: Listens on port `9070`. It runs on target Windows machines, receives commands from the Master, and executes system-level operations or distributed processing tasks.

```mermaid
graph TD
    User([User / CLI]) -->|HTTP POST| Master
    
    subgraph "Master Node"
        Master[Master Application\n:9080]
        Config[(config.json)]
        Master -.Reads.-> Config
    end

    subgraph "Slave Nodes (Windows)"
        Slave1[Slave 'Ahmed'\n192.168.1.18:9070]
        Slave2[Slave 'Nour'\n192.168.1.16:9070]
        Slave3[Slave 'HP'\n127.0.0.1:9070]
    end

    Master -- Tasks --> Slave1
    Master -- Tasks --> Slave2
    Master -- Tasks --> Slave3
```

---

## Architecture details and Features

### How the Master Knows About Slaves (Configuration)
The Master maintains a list of connected slaves using a `config.json` file. 

**Code Snippet: `Master/config.json`**
```json
[
    {"IP": "192.168.1.18", "Slave": 1,"Slave_Name":"Ahmed"},
    {"IP": "192.168.1.16", "Slave": 3,"Slave_Name":"Nour"},
    {"IP": "127.0.0.1", "Slave": 2,"Slave_Name":"HP"}
]
```

**Code Snippet: Configuration Loader (`Master/main.go`)**
```go
func Config() map[string]string {
	// ... file opening logic ...
	var slaves []Slave
	json.Unmarshal(json_data, &slaves)
	
    // Creates a mapping between the slave's Name and IP
	slaves_mp := make(map[string]string, len(slaves))
	for i := 0; i < len(slaves); i++ {
		slaves_mp[slaves[i].Slave_name] = slaves[i].IP
	}
	return slaves_mp
}
```

---

### Feature 1: Remote Shutdown (`/Shutdown`)
This feature allows the Master to send a shutdown signal to a specific remote machine (Slave). 

#### Workflow:
1. The user sends an HTTP POST request to the Master with the name of the slave in the request body.
2. The Master looks up the slave's IP address.
3. The Master sends a POST request to `http://<Slave_IP>:9070/Shutdown`.
4. The Slave receives the request and executes the native Windows shutdown command.

```mermaid
sequenceDiagram
    participant User
    participant Master
    participant Slave (Ahmed)

    User->>Master: POST /Shutdown -d "Ahmed"
    Master->>Master: Lookup "Ahmed" -> 192.168.1.18
    Master->>Slave (Ahmed): POST http://192.168.1.18:9070/Shutdown
    Slave (Ahmed)->>Slave (Ahmed): exec.Command("shutdown", "-s", "-t", "0")
    Slave (Ahmed)-->>Master: Success Response
    Master-->>User: "The Pc Name: Ahmed With IP: 192.168.1.18"
```

**Code Snippet: Slave executing the Shutdown (`Slave/main.go`)**
```go
func doShutdown(w http.ResponseWriter, r *http.Request) {
    // ... validation logic ...
	var cmd *exec.Cmd
	cmd = exec.Command("shutdown", "-s", "-t", "0") // Windows specific command
	err := cmd.Run()
    // ...
}
```

---

### Feature 2: Remote Desktop Background Change (`/Background`)
This feature allows the user to remotely change the desktop wallpaper of a Slave machine.

#### Workflow:
1. The user sends a JSON payload containing the local path of an image and the target Slave's name to the Master.
2. The Master opens the image file and packages it as `multipart/form-data`.
3. The Master sends the file over HTTP to the target Slave.
4. The Slave receives the file, saves it in a local directory, and dynamically runs a PowerShell script utilizing the Windows `user32.dll` API to change the wallpaper. 

```mermaid
sequenceDiagram
    participant User
    participant Master
    participant Slave (Ahmed)

    User->>Master: POST /Background {"path": "img.png", "name": "Ahmed"}
    Master->>Master: Read local image & prepare multipart form
    Master->>Slave (Ahmed): POST /Background (Uploads the Image File)
    
    Slave (Ahmed)->>Slave (Ahmed): Save image to ./data/Background/uploaded_img.png
    Slave (Ahmed)->>Slave (Ahmed): Run PowerShell script using SystemParametersInfo
    
    Slave (Ahmed)-->>Master: "File Uploaded and Background Set Successfully!"
    Master-->>User: "Message Received The Name: Ahmed"
```

**Code Snippet: Slave setting wallpaper on Windows (`Slave/main.go`)**
```go
// Generates a C# wrapper in PowerShell to invoke Windows API directly
psScript := fmt.Sprintf(`$ErrorActionPreference = "Stop"
    $wallpaperPath = "%s"
    $code = @'
    using System;
    using System.Runtime.InteropServices;
    public class Win32 {
        [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        public static extern int SystemParametersInfo(int uAction, int uParam, string lpvParam, int fuWinIni);
    }
    '@
    Add-Type -TypeDefinition $code -ErrorAction Stop
    $result = [Win32]::SystemParametersInfo(20, 0, $wallpaperPath, 3)
`, normalizedPath)

cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
```

---

### Feature 3: Distributed File Processing Map-Reduce (`/FileChunk`)
This feature transforms the Master-Slave setup into a distributed computing cluster used to rapidly count character occurrences across massive files (e.g., DNA `.fna` sequences).

#### Workflow:
1. The user sends the path of a large text file to the Master.
2. The Master reads the file streamingly line by line.
3. Every line is packaged as a "chunk" and assigned to one of the available Slaves in a **Round-Robin** fashion to balance the CPU load.
4. Each Slave counts the characters in that specific chunk and returns a map/dictionary of the results (e.g., `{"A": 10, "C": 5}`).
5. The Master waits for all chunk results from the Slaves via Go channels, aggregates the partial results into a single global result map, and returns the final counts.

```mermaid
sequenceDiagram
    participant User
    participant Master
    participant Slave 1
    participant Slave 2

    User->>Master: POST /FileChunk -d "gene.fna"
    Master->>Master: Read Line 1 (Chunk 1)
    Master-)Slave 1: Async POST /FileChunk (Chunk 1)
    
    Master->>Master: Read Line 2 (Chunk 2)
    Master-)Slave 2: Async POST /FileChunk (Chunk 2)
    
    Note over Slave 1: Counts characters:<br/>"A": 2, "C": 1
    Note over Slave 2: Counts characters:<br/>"A": 1, "T": 3
    
    Slave 1-->>Master: Result { "A": 2, "C": 1 }
    Slave 2-->>Master: Result { "A": 1, "T": 3 }
    
    Master->>Master: Aggregate sums:<br/>Global {"A": 3, "C": 1, "T": 3}
    Master-->>User: Total Aggregated Character Counts JSON
```

**Code Snippet: Master's Round-Robin Distribution (`Master/main.go`)**
```go
// Read file line by line
for scanner.Scan() {
    line := strings.TrimSpace(scanner.Text())
    chunk := ChunkJson{Content: line, FileID: 1, ChunkID: chunkID}
    
    // Determine which slave gets this chunk using modulo (Round Robin)
    startIdx := chunkID % len(slaves)

    // Send asynchronously
    go func(c ChunkJson, idx int) {
        success, result := sendToSlave(c, idx)
        // Send the result map back to the main thread via a channel
        results <- SendResult{Success: success, Result: result}
    }(chunk, startIdx)

    chunkID++
}
```

**Code Snippet: Slave's Character Counting Logic (`Slave/main.go`)**
```go
func doFileChunk(w http.ResponseWriter, r *http.Request) {
    // ... decode json ...
	result := make(map[string]int)
    
    // Increment the counter for every character found in the chunk
	for _, v := range strings.TrimSpace(chunk.Content) {
		result[string(v)]++
	}

    // Return the counted map to the Master
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "ok",
		"result":   result,
		"chunk_id": chunk.ChunkID,
	})
}
```
