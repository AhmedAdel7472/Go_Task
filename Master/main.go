package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	// "sort"
)

// Slaves holds the mapping of Slave Names to their IP Addresses.
var Slaves map[string]string

// BgJson defines the expected JSON payload for the /Background endpoint.
type BgJson struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// SendResult holds the response from a Slave after it processes a chunk.
type SendResult struct {
	Success bool
	Result  map[string]int
}

// slaveResp defines the JSON response structure returned by the Slave's /FileChunk endpoint.
type slaveResp struct {
	Status  string         `json:"status"`
	Result  map[string]int `json:"result"`
	ChunkID int            `json:"chunk_id"`
}

// ChunkJson defines the payload sent to a Slave containing the text to process.
type ChunkJson struct {
	Content string `json:"content"`
	FileID  int    `json:"file_id"`
	ChunkID int    `json:"chunk_id"`
}

// Slave defines the configuration structure for a single slave read from config.json.
type Slave struct {
	IP         string `json:"ip"`
	Slave_id   int    `json:"slave"`
	Slave_name string `json:"slave_name"`
}

// Config reads the slave configurations from "config.json" into memory.
// Phase: Startup Initialization.
func Config() map[string]string {

	// 1. Open the configuration file.
	json_file, err := os.Open("./config.json")
	if err != nil {
		fmt.Println("Error in opening file")
		return nil
	}

	// 2. Read the file contents.
	json_data, err := io.ReadAll(json_file)
	if err != nil {
		fmt.Println("Error in reading json content")
		return nil
	}

	// 3. Unmarshal (parse) the JSON data into a slice of Slave structs.
	var slaves []Slave
	json.Unmarshal(json_data, &slaves)
	
	// 4. Transform the slice into a map for fast IP lookups by Slave_name.
	slaves_mp := make(map[string]string, len(slaves))
	for i := 0; i < len(slaves); i++ {
		slaves_mp[slaves[i].Slave_name] = slaves[i].IP
	}

	return slaves_mp
}

// goShutdown handles the /Shutdown endpoint.
// Phase: Receive request from user -> Lookup Slave IP -> Forward shutdown command to Slave.
func goShutdown(w http.ResponseWriter, r *http.Request) {

	if r.Method != http.MethodPost {
		http.Error(w, "Only Post Methods are allowed", http.StatusMethodNotAllowed)
		return
	}

	// 1. Read the target slave name from the request body.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Error in reading message", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	msg := string(body)
	var response string
	
	// 2. Look up the Slave's IP address.
	slave_ip, ok := Slaves[msg]
	if !ok || slave_ip == "" {
		fmt.Println("Can't Found The Name: ", msg)
		response = "Can't Found The Name: " + msg
		http.Error(w, response, http.StatusBadRequest)
		return
	}

	fmt.Println("Received Message: ", msg)
	response = "Message Received The Name: " + msg + "\n"
	w.Write([]byte(response))
	
	// 3. Forward the shutdown POST request to the target Slave.
	url := "http://" + slave_ip + "/Shutdown"
	resp, err := http.Post(url, "application/json", nil)
	if err != nil {
		fmt.Println("Error making request:", err)
		return
	}
	defer resp.Body.Close()

	// 4. Read and log the response from the Slave.
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println("Error reading response:", err)
		return
	}
	fmt.Println("Status Code:", resp.StatusCode)
	fmt.Println("Response from server:", string(responseBody))
	response = "The Pc Name: " + msg + " With IP: " + slave_ip + "\n"
	w.Write([]byte(response))
}

// goFileChunk handles the /FileChunk endpoint.
// Phase: Read a local file -> Split into chunks -> Distribute to Slaves asynchronously -> Aggregate results.
func goFileChunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	// 1. Read the file path from the request body and open the file.
	path, _ := io.ReadAll(r.Body)
	file, err := os.Open(strings.TrimSpace(string(path)))
	if err != nil {
		http.Error(w, "Can't open file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// 2. Extract the available slave IP addresses into a list.
	slaves := []string{}
	for _, addr := range Slaves {
		slaves = append(slaves, addr)
	}
	if len(slaves) == 0 {
		http.Error(w, "No slaves", http.StatusServiceUnavailable)
		return
	}

	// 3. Create a channel to collect asynchronous results from the Slaves.
	results := make(chan SendResult, 1000)

	// Helper function to send a chunk to a specific Slave.
	sendToSlave := func(chunk ChunkJson, startIdx int) (bool, map[string]int) {
		data, _ := json.Marshal(chunk)

		// Implement basic failover: try other slaves if the assigned one is offline.
		for i := 0; i < len(slaves); i++ {
			addr := slaves[(startIdx+i)%len(slaves)]

			url := fmt.Sprintf("http://%s/FileChunk", addr)

			resp, err := http.Post(
				url,
				"application/json",
				bytes.NewBuffer(data),
			)

			// If successful, parse and return the Slave's character count result.
			if err == nil && resp.StatusCode == http.StatusOK {
				var slaveResp slaveResp
				if err := json.NewDecoder(resp.Body).Decode(&slaveResp); err == nil {
					resp.Body.Close()
					return true, slaveResp.Result
				}
				resp.Body.Close()
			}
			if resp != nil {
				resp.Body.Close()
			}
		}
		return false, nil
	}

	chunkID := 0
	scanner := bufio.NewScanner(file)

	// 4. Stream the file line by line to prevent memory overload.
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		chunk := ChunkJson{Content: line, FileID: 1, ChunkID: chunkID}
		
		// 5. Round-Robin Distribution: Determine which slave gets the chunk.
		startIdx := chunkID % len(slaves)

		// 6. Launch a Goroutine to send the chunk asynchronously without blocking.
		go func(c ChunkJson, idx int) {
			success, result := sendToSlave(c, idx)
			// Send the outcome into the results channel.
			results <- SendResult{Success: success, Result: result}
		}(chunk, startIdx)

		chunkID++
	}
	total := chunkID

	// 7. Wait and Aggregate: Pull results from the channel and combine them.
	success := 0
	globalResult := make(map[string]int)

	for i := 0; i < total; i++ {
		res := <-results // Blocks until a result is received.
		if res.Success {
			success++
			// Add the slave's partial counts to the global total.
			for char, count := range res.Result {
				globalResult[char] += count
			}
		}
	}

	// 8. Return the final aggregated character counts to the User.
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"total":   total,
		"success": success,
		"failed":  total - success,
		"result":  globalResult,
	})
}

// goBackground handles the /Background endpoint.
// Phase: Receive image path -> Read image file locally -> Send it via multipart form to the Slave.
func goBackground(w http.ResponseWriter, r *http.Request) {

	if r.Method != http.MethodPost {
		http.Error(w, "Only Post Methods are allowed", http.StatusMethodNotAllowed)
		return
	}

	// 1. Parse the incoming JSON requesting the background change.
	var bgjson BgJson
	err := json.NewDecoder(r.Body).Decode(&bgjson)
	if err != nil {
		http.Error(w, "Invalid Json", http.StatusBadRequest)
		return
	}

	fmt.Println("Received Successfully:")

	// 2. Open the image file from the Master's local filesystem.
	file_path := bgjson.Path
	file, err := os.Open(file_path)
	if err != nil {
		http.Error(w, "Can't Open The File", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// 3. Construct a multipart/form-data request to stream the file.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filepath.Base(file_path))
	if err != nil {
		http.Error(w, "Can't Create Form File", http.StatusBadRequest)
		return
	}
	io.Copy(part, file)
	writer.Close()

	var response string
	
	// 4. Look up the target Slave IP.
	slave_ip, ok := Slaves[bgjson.Name]
	if !ok || slave_ip == "" {
		fmt.Println("Can't Found The Name: ", bgjson.Name)
		response = "Can't Found The Name: " + bgjson.Name
		http.Error(w, response, http.StatusBadRequest)
		return
	}

	response = "Message Received The Name: " + bgjson.Name + "\n"
	url := "http://" + slave_ip  + "/Background"
	
	// 5. Send the HTTP POST request carrying the image file to the Slave.
	req, err := http.NewRequest("POST", url, &body)
	if err != nil {
		http.Error(w, "Can't Create Request to "+url, http.StatusBadRequest)
		return
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "Can't Send The Request to "+url, http.StatusBadRequest)
		return
	}
	defer resp.Body.Close()
	
	// 6. Respond to the User.
	fmt.Println("File Uploaded Successfully...")
	w.Write([]byte(response))
}

// main is the entry point for the Master application.
func main() {
	// 1. Initialize the HTTP Server.
	server := http.Server{
		Addr: "0.0.0.0:9080",
	}
	
	// 2. Load the Slaves mapping from the configuration file.
	Slaves = Config()
	fmt.Println("Listen on:9080")
	
	// 3. Register the HTTP route handlers.
	http.HandleFunc("/Shutdown", goShutdown)
	http.HandleFunc("/Background", goBackground)
	http.HandleFunc("/FileChunk", goFileChunk)

	// 4. Start listening for incoming HTTP requests from the User.
	server.ListenAndServe()
}
