package source

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lumina-amber/internal/model"
)

func TestParseADBDevices(t *testing.T) {
	sample := `List of devices attached
R58M12345AB            device usb:1-2 product:panther model:Pixel_7 device:panther transport_id:1
192.168.1.88:5555      device product:kalama model:Galaxy_S23 transport_id:2
ABCD9999               unauthorized usb:1-3 transport_id:3
`
	devs := ParseADBDevices(sample)
	if len(devs) != 3 {
		t.Fatalf("expected 3 devices, got %d", len(devs))
	}
	if devs[0].Model != "Pixel 7" || devs[0].IsWiFi || devs[0].ToDescriptor().State != StateReady {
		t.Fatalf("unexpected device 0: %+v", devs[0])
	}
	if !devs[1].IsWiFi || devs[1].Model != "Galaxy S23" {
		t.Fatalf("unexpected device 1: %+v", devs[1])
	}
	if devs[2].ToDescriptor().State != StateUnauthorized {
		t.Fatalf("expected device 2 unauthorized, got %+v", devs[2].ToDescriptor())
	}
}

func TestParseADBScanOutput(t *testing.T) {
	sample := "" +
		"2048000|1731412527|/sdcard/DCIM/Camera/IMG 20261112.jpg\n" +
		"1024|1731412527|/sdcard/DCIM/.thumbnails/thumb.jpg\n" +
		"4096000|1731412530|/sdcard/Movies/VID_001.mp4\n" +
		"512|1731412530|/sdcard/DCIM/Camera/.trashed-123-IMG.jpg\n" +
		"0|1731412530|/sdcard/DCIM/Camera/empty.jpg\n"

	files := ParseADBScanOutput("adb:test", sample, model.MediaFilter{
		IncludePhotos: true,
		IncludeVideos: true,
	})
	if len(files) != 2 {
		t.Fatalf("expected 2 valid media files, got %d: %+v", len(files), files)
	}
	if files[0].Name != "IMG 20261112.jpg" || files[0].Kind != model.MediaPhoto {
		t.Fatalf("unexpected file 0: %+v", files[0])
	}
	if files[1].Name != "VID_001.mp4" || files[1].Kind != model.MediaVideo {
		t.Fatalf("unexpected file 1: %+v", files[1])
	}

	photosOnly := ParseADBScanOutput("adb:test", sample, model.MediaFilter{
		IncludePhotos: true,
		IncludeVideos: false,
	})
	if len(photosOnly) != 1 {
		t.Fatalf("expected 1 photo when videos excluded, got %d", len(photosOnly))
	}
}

func TestMountedSourceScan(t *testing.T) {
	tmp := t.TempDir()
	dcim := filepath.Join(tmp, "DCIM", "Camera")
	thumbs := filepath.Join(tmp, "DCIM", ".thumbnails")
	_ = os.MkdirAll(dcim, 0o755)
	_ = os.MkdirAll(thumbs, 0o755)

	_ = os.WriteFile(filepath.Join(dcim, "IMG_001.jpg"), []byte("jpegdata"), 0o644)
	_ = os.WriteFile(filepath.Join(dcim, "VID_001.mp4"), []byte("mp4data"), 0o644)
	_ = os.WriteFile(filepath.Join(thumbs, "thumb.jpg"), []byte("thumb"), 0o644)
	_ = os.WriteFile(filepath.Join(dcim, ".trashed-1-IMG.jpg"), []byte("trash"), 0o644)

	ms := NewMountedSource(NewMountedDescriptor(tmp))
	files, err := ms.Scan(context.Background(), model.DefaultConfig().SourceDirs, model.MediaFilter{
		IncludePhotos: true,
		IncludeVideos: true,
	})
	if err != nil {
		t.Fatalf("scan mounted: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d: %+v", len(files), files)
	}
}

func TestMountedSourceScanGVFSLayout(t *testing.T) {
	tmp := t.TempDir()
	internal := filepath.Join(tmp, "内部存储设备")
	dcim := filepath.Join(internal, "DCIM", "Camera")
	pics := filepath.Join(internal, "Pictures", "Screenshots")
	thumbs := filepath.Join(internal, "DCIM", ".thumbnails")
	_ = os.MkdirAll(dcim, 0o755)
	_ = os.MkdirAll(pics, 0o755)
	_ = os.MkdirAll(thumbs, 0o755)

	_ = os.WriteFile(filepath.Join(dcim, "IMG_001.jpg"), []byte("jpegdata"), 0o644)
	_ = os.WriteFile(filepath.Join(pics, "Screen_001.png"), []byte("pngdata"), 0o644)
	_ = os.WriteFile(filepath.Join(thumbs, "thumb.jpg"), []byte("thumb"), 0o644)

	ms := NewMountedSource(NewMountedDescriptor(tmp))
	files, err := ms.Scan(context.Background(), model.DefaultConfig().SourceDirs, model.MediaFilter{
		IncludePhotos: true,
		IncludeVideos: true,
	})
	if err != nil {
		t.Fatalf("scan gvfs mounted: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files in GVFS layout, got %d: %+v", len(files), files)
	}

	// Also verify "/sdcard" (without trailing slash) maps to the inner storage root without duplicates.
	rootFiles, err := ms.Scan(context.Background(), []string{"/sdcard", "/sdcard/DCIM"}, model.MediaFilter{
		IncludePhotos: true,
		IncludeVideos: true,
	})
	if err != nil {
		t.Fatalf("scan /sdcard on gvfs mounted: %v", err)
	}
	if len(rootFiles) != 2 {
		t.Fatalf("expected 2 unique files when scanning /sdcard, got %d: %+v", len(rootFiles), rootFiles)
	}
}

func TestADBSourceScanWithMockADB(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses Linux find and GNU stat -c to execute the generated Android shell script")
	}

	tmp := t.TempDir()
	realRoot := filepath.Join(tmp, "storage", "self", "primary")
	dcimCam := filepath.Join(realRoot, "DCIM", "Camera")
	thumbs := filepath.Join(realRoot, "DCIM", ".thumbnails")
	pics := filepath.Join(realRoot, "Pictures", "Screenshots")
	appData := filepath.Join(realRoot, "Android", "data", "com.example", "files")
	appObb := filepath.Join(realRoot, "Android", "obb", "com.example")

	for _, dir := range []string{dcimCam, thumbs, pics, appData, appObb} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	_ = os.WriteFile(filepath.Join(dcimCam, "IMG 20261112.jpg"), []byte("jpegdata"), 0o644)
	_ = os.WriteFile(filepath.Join(dcimCam, "VID_001.mp4"), []byte("mp4data"), 0o644)
	_ = os.WriteFile(filepath.Join(dcimCam, "empty.jpg"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dcimCam, ".hidden.jpg"), []byte("hidden"), 0o644)
	_ = os.WriteFile(filepath.Join(dcimCam, ".trashed-123-IMG.jpg"), []byte("trashed"), 0o644)
	_ = os.WriteFile(filepath.Join(thumbs, "thumb.jpg"), []byte("thumb"), 0o644)
	_ = os.WriteFile(filepath.Join(pics, "shot.PNG"), []byte("pngdata"), 0o644)
	_ = os.WriteFile(filepath.Join(appData, "cache.jpg"), []byte("cache"), 0o644)
	_ = os.WriteFile(filepath.Join(appObb, "asset.png"), []byte("asset"), 0o644)

	sdcardLink := filepath.Join(tmp, "sdcard")
	if err := os.Symlink(realRoot, sdcardLink); err != nil {
		t.Fatalf("symlink sdcard: %v", err)
	}

	mockADB := filepath.Join(tmp, "adb")
	mockScript := "#!/bin/sh\nif [ \"$1\" = \"-s\" ] && [ \"$3\" = \"shell\" ]; then\n  exec sh -c \"$4\"\nfi\nexit 1\n"
	if err := os.WriteFile(mockADB, []byte(mockScript), 0o755); err != nil {
		t.Fatalf("write mock adb: %v", err)
	}

	src := NewADBSource(mockADB, SourceDescriptor{
		ID:    "adb:test-serial",
		Name:  "Test Phone (USB)",
		Kind:  model.SourceADB,
		State: StateReady,
	})
	filter := model.MediaFilter{IncludePhotos: true, IncludeVideos: true}

	// Scan configured subdirs under symlinked /sdcard (with trailing slash and missing Movies dir)
	files, err := src.Scan(context.Background(), []string{
		filepath.Join(sdcardLink, "DCIM") + "/",
		filepath.Join(sdcardLink, "Pictures"),
		filepath.Join(sdcardLink, "Movies"),
	}, filter)
	if err != nil {
		t.Fatalf("scan subdirs failed: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("expected 3 valid media files from subdirs, got %d: %+v", len(files), files)
	}

	// Scan symlink root /sdcard directly (must follow symlink and prune Android/data, Android/obb, and dot-dirs)
	rootFiles, err := src.Scan(context.Background(), []string{sdcardLink}, filter)
	if err != nil {
		t.Fatalf("scan symlink root failed: %v", err)
	}
	if len(rootFiles) != 3 {
		t.Fatalf("expected 3 valid media files from symlink root, got %d: %+v", len(rootFiles), rootFiles)
	}
}

func TestBuildADBScanScript(t *testing.T) {
	script := buildADBScanScript([]string{"/sdcard/DCIM/", " /sdcard/Pictures ", ""})
	if script == "" {
		t.Fatal("expected non-empty scan script")
	}
	if strings.Contains(script, `"$d/."`) || strings.Contains(script, "/./") {
		t.Fatalf("scan script must not inject /./ into find root: %s", script)
	}
	if !strings.Contains(script, "'/sdcard/DCIM' '/sdcard/Pictures'") {
		t.Fatalf("unexpected quoted dirs in script: %s", script)
	}
	if buildADBScanScript(nil) != "" {
		t.Fatal("expected empty script for empty dirs")
	}
}
