package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestGroupFolderJSONRoundTrip checks that a campaign folder label is stored
// under "folder", omitted when empty, and restored on read.
func TestGroupFolderJSONRoundTrip(t *testing.T) {
	with, err := json.Marshal(Group{Folder: "Leads"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"folder":"Leads"`) {
		t.Fatalf("marshal with folder = %s", with)
	}

	empty, err := json.Marshal(Group{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), `"folder"`) {
		t.Fatalf("empty folder leaked into JSON: %s", empty)
	}

	var g Group
	if err := json.Unmarshal([]byte(`{"id":"a","folder":"X"}`), &g); err != nil {
		t.Fatal(err)
	}
	if g.ID != "a" || g.Folder != "X" {
		t.Fatalf("unmarshaled group = %+v", g)
	}
}

// TestGroupFolderColorJSON checks that a badge color is stored under folder_color and omitted when empty.
func TestGroupFolderColorJSON(t *testing.T) {
	with, err := json.Marshal(Group{Folder: "Offers", FolderColor: "#1d4ed8"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"folder_color":"#1d4ed8"`) {
		t.Fatalf("marshal with color = %s", with)
	}
	empty, err := json.Marshal(Group{Folder: "Offers"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "folder_color") || strings.Contains(string(empty), "transparent") {
		t.Fatalf("empty color leaked: %s", empty)
	}
	var g Group
	if err := json.Unmarshal([]byte(`{"folder":"Dating"}`), &g); err != nil {
		t.Fatal(err)
	}
	if g.Folder != "Dating" || g.FolderColor != "" {
		t.Fatalf("old group = %+v", g)
	}
}
