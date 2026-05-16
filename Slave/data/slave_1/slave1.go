package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ChunkJson defines the structure for the data chunk received from the Master.
// It contains the string content to process, a file ID, and a chunk ID.
type ChunkJson struct {
	Content string `json:"content"`
	FileID  int    `json:"file_id"`
	ChunkID int    `json:"chunk_id"`
}

// doShutdown handles the "/Shutdown" HTTP POST endpoint.
// Phase: Receives command, triggers a system shutdown on the local machine.
func doShutdown(w http.ResponseWriter, r *http.Request) {

	// 1. Verify the request method is POST.
	if r.Method != http.MethodPost {
		http.Error(w, "Only Post Methods are allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	// 2. Prepare and execute the Windows shutdown command.
	// "-s" initiates shutdown, "-t 0" specifies zero seconds delay.
	var cmd *exec.Cmd
	cmd = exec.Command("shutdown", "-s", "-t", "0")
	err := cmd.Run()
	if err != nil {
		fmt.Fprintf(w, "Error shutting down: %v", err)
		return
	}
	
	// 3. Respond to the Master that the shutdown was initiated successfully.
	fmt.Fprintln(w, "Shutting down the computer...")
}

// doFileChunk handles the "/FileChunk" HTTP POST endpoint.
// Phase: Receives a line of text, counts the characters, and returns the result.
func doFileChunk(w http.ResponseWriter, r *http.Request) {
	// 1. Verify the request method is POST.
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	// 2. Decode the incoming JSON payload into the ChunkJson struct.
	var chunk ChunkJson
	if err := json.NewDecoder(r.Body).Decode(&chunk); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	fmt.Printf("[Slave 1] Got chunk %d: %s\n", chunk.ChunkID, chunk.Content)

	// 3. Process the chunk: Count the occurrences of each character.
	result := make(map[string]int)
	for _, v := range strings.TrimSpace(chunk.Content) {
		result[string(v)]++
	}

	// 4. Return the calculated character counts back to the Master as JSON.
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "ok",
		"result":   result,
		"chunk_id": chunk.ChunkID,
	})
}

// doBackground handles the "/Background" HTTP POST endpoint.
// Phase: Receives an image file via multipart form, saves it locally, and updates the Windows wallpaper.
func doBackground(w http.ResponseWriter, r *http.Request) {

	// 1. Verify the request method is POST.
	if r.Method != http.MethodPost {
		http.Error(w, "Only Post Allowed", http.StatusMethodNotAllowed)
		return
	}

	// 2. Parse the multipart form data (limit to 10 MB).
	err := r.ParseMultipartForm(10 << 20)
	if err != nil {
		http.Error(w, "File is too large", http.StatusBadRequest)
		return
	}

	// 3. Retrieve the file from the form data.
	file, handler, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "Error in Retreiving file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	fmt.Println("File Received: ", handler.Filename)
	
	// 4. Create the target directory if it doesn't exist.
	os.MkdirAll(filepath.Join(".", "data", "Background"), os.ModePerm)

	// 5. Save the received file to the local disk.
	dstPath := filepath.Join(".", "data", "Background", "uploaded_"+handler.Filename)
	dst, err := os.Create(dstPath)
	if err != nil {
		http.Error(w, "Error in Saving file", http.StatusInternalServerError)
		return
	}
	_, err = io.Copy(dst, file)
	if err != nil {
		http.Error(w, "Error copying file", http.StatusInternalServerError)
		return
	}

	var cmd *exec.Cmd
	absolutePath, err := filepath.Abs(dstPath)
	if err != nil {
		http.Error(w, "Error Can't Research to Path File ", http.StatusInternalServerError)
	}

	fmt.Println("OS is Windows")
	// Sync and close the file to ensure it's fully written to disk before we try to use it as a wallpaper.
	dst.Sync()
	dst.Close()
	
	// Format the path for PowerShell compatibility.
	normalizedPath := filepath.ToSlash(absolutePath)
	fmt.Printf("Normalized Path: %s\n", normalizedPath)
	
	// 6. Dynamically generate a PowerShell script to change the Windows desktop wallpaper.
	// It uses C# inline code to access the Windows API (user32.dll -> SystemParametersInfo).
	psScript := fmt.Sprintf(`$ErrorActionPreference = "Stop"
$wallpaperPath = "%s"

if (-not (Test-Path $wallpaperPath)) {
    Write-Host "Error: File not found: $wallpaperPath"
    exit 2
}

$code = @'
using System;
using System.Runtime.InteropServices;

public class Win32 {
    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern int SystemParametersInfo(int uAction, int uParam, string lpvParam, int fuWinIni);

    [DllImport("kernel32.dll")]
    public static extern int GetLastError();
}
'@

try {
    Add-Type -TypeDefinition $code -ErrorAction Stop
    $result = [Win32]::SystemParametersInfo(20, 0, $wallpaperPath, 3)

    if ($result -eq 0) {
        $errCode = [Win32]::GetLastError()
        Write-Host "SystemParametersInfo failed. Error Code: $errCode"
        exit $errCode
    }

    Write-Host "Success: Wallpaper changed to $wallpaperPath"
    exit 0
} catch {
    Write-Host "PowerShell Error: $($_.Exception.Message)"
    exit 1
}`, normalizedPath)

	// Execute the generated PowerShell script.
	cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
	if cmd == nil {
		http.Error(w, "Failed to initialize command", http.StatusInternalServerError)
		return
	}
	
	output, errcmd := cmd.CombinedOutput()
	fmt.Println(string(output))
	// 7. Handle errors or send a success response back to the Master.
	if errcmd != nil {
		fmt.Printf("PowerShell Error: %v\n", errcmd)
		http.Error(w, "Failed to change background: "+string(output), http.StatusInternalServerError)
		return
	}
	
	fmt.Println("Set Background Successfully...")
	w.Write([]byte("File Uploaded and Background Set Successfully!"))
}

// main is the entry point for the Slave application.
func main() {
	// Configure the HTTP server to listen on port 9070.
	server := http.Server{
		Addr: "0.0.0.0:9081",
	}

	fmt.Println("Listen on:9081")
	
	// Register the endpoints and map them to their handler functions.
	http.HandleFunc("/Shutdown", doShutdown)
	http.HandleFunc("/Background", doBackground)
	http.HandleFunc("/FileChunk", doFileChunk)

	// Start listening for incoming HTTP requests from the Master.
	server.ListenAndServe()
}
