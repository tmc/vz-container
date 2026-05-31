package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// OCIClient handles OCI registry operations.
type OCIClient struct {
	client    *http.Client
	cacheDir  string
	authToken string
	platform  OCIPlatform
}

// NewOCIClient creates a new OCI registry client.
func NewOCIClient(cacheDir string) *OCIClient {
	return &OCIClient{
		client:   &http.Client{},
		cacheDir: cacheDir,
		platform: OCIPlatform{OS: "linux", Architecture: "arm64"},
	}
}

// SetPlatform sets the image platform selected from OCI indexes.
func (c *OCIClient) SetPlatform(platform OCIPlatform) {
	c.platform = platform
}

// OCIManifest represents an OCI image manifest.
type OCIManifest struct {
	SchemaVersion int             `json:"schemaVersion"`
	MediaType     string          `json:"mediaType"`
	Config        OCIDescriptor   `json:"config"`
	Layers        []OCIDescriptor `json:"layers"`
}

// OCIIndex represents an OCI image index (manifest list).
type OCIIndex struct {
	SchemaVersion int                `json:"schemaVersion"`
	MediaType     string             `json:"mediaType"`
	Manifests     []OCIIndexManifest `json:"manifests"`
}

// OCIIndexManifest represents a manifest entry in an index.
type OCIIndexManifest struct {
	MediaType string       `json:"mediaType"`
	Digest    string       `json:"digest"`
	Size      int64        `json:"size"`
	Platform  *OCIPlatform `json:"platform,omitempty"`
}

// OCIPlatform describes the platform for a manifest.
type OCIPlatform struct {
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
	Variant      string `json:"variant,omitempty"`
}

func parseOCIPlatform(s string) (OCIPlatform, error) {
	if s == "" {
		s = "linux/arm64"
	}
	osName, arch, ok := strings.Cut(s, "/")
	if !ok || osName == "" || arch == "" {
		return OCIPlatform{}, fmt.Errorf("invalid platform %q (expected os/arch)", s)
	}
	if osName != "linux" {
		return OCIPlatform{}, fmt.Errorf("unsupported platform OS %q", osName)
	}
	switch arch {
	case "arm64", "amd64":
	default:
		return OCIPlatform{}, fmt.Errorf("unsupported platform architecture %q", arch)
	}
	return OCIPlatform{OS: osName, Architecture: arch}, nil
}

// OCIDescriptor represents a content descriptor.
type OCIDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

// OCIConfig represents the OCI image configuration.
type OCIConfig struct {
	Architecture string         `json:"architecture"`
	OS           string         `json:"os"`
	Config       OCIImageConfig `json:"config"`
	RootFS       OCIRootFS      `json:"rootfs"`
}

// OCIImageConfig holds container configuration.
type OCIImageConfig struct {
	Env        []string          `json:"Env"`
	Cmd        []string          `json:"Cmd"`
	Entrypoint []string          `json:"Entrypoint"`
	WorkingDir string            `json:"WorkingDir"`
	User       string            `json:"User"`
	Labels     map[string]string `json:"Labels"`
}

// OCIRootFS describes the rootfs.
type OCIRootFS struct {
	Type    string   `json:"type"`
	DiffIDs []string `json:"diff_ids"`
}

// PullImage pulls an OCI image from a registry.
func (c *OCIClient) PullImage(ctx context.Context, ref *ImageRef) (*PulledImage, error) {
	// Create cache directories
	imageDir := filepath.Join(c.cacheDir, "images", ref.Repository, c.platform.OS+"-"+c.platform.Architecture)
	layersDir := filepath.Join(c.cacheDir, "layers")
	if err := os.MkdirAll(imageDir, 0755); err != nil {
		return nil, fmt.Errorf("create image dir: %w", err)
	}
	if err := os.MkdirAll(layersDir, 0755); err != nil {
		return nil, fmt.Errorf("create layers dir: %w", err)
	}

	// Get auth token for Docker Hub
	if ref.Registry == "docker.io" {
		token, err := c.getDockerHubToken(ctx, ref.Repository)
		if err != nil {
			return nil, fmt.Errorf("get auth token: %w", err)
		}
		c.authToken = token
	}

	// Fetch manifest
	logf("Fetching manifest for %s:%s", ref.Repository, ref.Tag)
	manifest, err := c.fetchManifest(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}

	// Fetch config
	logf("Fetching config %s", manifest.Config.Digest[:19])
	config, err := c.fetchConfig(ctx, ref, manifest.Config)
	if err != nil {
		return nil, fmt.Errorf("fetch config: %w", err)
	}

	// Pull layers
	var layerPaths []string
	for i, layer := range manifest.Layers {
		logf("Pulling layer %d/%d: %s", i+1, len(manifest.Layers), layer.Digest[:19])
		layerPath, err := c.pullLayer(ctx, ref, layer, layersDir)
		if err != nil {
			return nil, fmt.Errorf("pull layer %s: %w", layer.Digest, err)
		}
		layerPaths = append(layerPaths, layerPath)
	}

	// Save manifest and config
	manifestPath := filepath.Join(imageDir, "manifest.json")
	if err := writeJSON(manifestPath, manifest); err != nil {
		return nil, fmt.Errorf("save manifest: %w", err)
	}

	configPath := filepath.Join(imageDir, "config.json")
	if err := writeJSON(configPath, config); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	return &PulledImage{
		Ref:        ref,
		Manifest:   manifest,
		Config:     config,
		LayerPaths: layerPaths,
		ImageDir:   imageDir,
	}, nil
}

// PulledImage represents a pulled OCI image.
type PulledImage struct {
	Ref        *ImageRef
	Manifest   *OCIManifest
	Config     *OCIConfig
	LayerPaths []string
	ImageDir   string
}

// getDockerHubToken gets an anonymous auth token for Docker Hub.
func (c *OCIClient) getDockerHubToken(ctx context.Context, repository string) (string, error) {
	url := fmt.Sprintf("https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull", repository)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("auth failed: %s", resp.Status)
	}

	var result struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	return result.Token, nil
}

// fetchManifest fetches the image manifest, handling manifest indexes.
func (c *OCIClient) fetchManifest(ctx context.Context, ref *ImageRef) (*OCIManifest, error) {
	registryURL := c.getRegistryURL(ref.Registry)
	url := fmt.Sprintf("%s/v2/%s/manifests/%s", registryURL, ref.Repository, ref.Tag)
	if ref.Digest != "" {
		url = fmt.Sprintf("%s/v2/%s/manifests/%s", registryURL, ref.Repository, ref.Digest)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	// Accept various manifest types including indexes
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
	}, ", "))

	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("fetch manifest failed: %s: %s", resp.Status, string(body))
	}

	// Read body for potential re-parsing
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// Check if it's an index/manifest list
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "index") || strings.Contains(contentType, "manifest.list") {
		var index OCIIndex
		if err := json.Unmarshal(body, &index); err != nil {
			return nil, fmt.Errorf("parse index: %w", err)
		}

		digest := c.selectPlatformManifest(&index)
		if digest == "" {
			return nil, fmt.Errorf("no suitable manifest found for %s/%s", c.platform.OS, c.platform.Architecture)
		}

		logf("Selected platform manifest: %s", digest[:19])

		// Fetch the platform-specific manifest
		return c.fetchManifestByDigest(ctx, ref, digest)
	}

	// It's a direct manifest
	var manifest OCIManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return nil, err
	}

	return &manifest, nil
}

// selectPlatformManifest selects a manifest for the configured platform.
func (c *OCIClient) selectPlatformManifest(index *OCIIndex) string {
	for _, m := range index.Manifests {
		if m.Platform != nil &&
			m.Platform.OS == c.platform.OS &&
			m.Platform.Architecture == c.platform.Architecture {
			return m.Digest
		}
	}
	return ""
}

// fetchManifestByDigest fetches a specific manifest by digest.
func (c *OCIClient) fetchManifestByDigest(ctx context.Context, ref *ImageRef, digest string) (*OCIManifest, error) {
	registryURL := c.getRegistryURL(ref.Registry)
	url := fmt.Sprintf("%s/v2/%s/manifests/%s", registryURL, ref.Repository, digest)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
	}, ", "))

	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("fetch manifest by digest failed: %s: %s", resp.Status, string(body))
	}

	var manifest OCIManifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return nil, err
	}

	return &manifest, nil
}

// fetchConfig fetches the image configuration.
func (c *OCIClient) fetchConfig(ctx context.Context, ref *ImageRef, desc OCIDescriptor) (*OCIConfig, error) {
	registryURL := c.getRegistryURL(ref.Registry)
	url := fmt.Sprintf("%s/v2/%s/blobs/%s", registryURL, ref.Repository, desc.Digest)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch config failed: %s", resp.Status)
	}

	var config OCIConfig
	if err := json.NewDecoder(resp.Body).Decode(&config); err != nil {
		return nil, err
	}

	return &config, nil
}

// pullLayer downloads a layer blob to the cache.
func (c *OCIClient) pullLayer(ctx context.Context, ref *ImageRef, desc OCIDescriptor, layersDir string) (string, error) {
	// Check if layer already cached
	digestHash := strings.TrimPrefix(desc.Digest, "sha256:")
	layerPath := filepath.Join(layersDir, digestHash+".tar.gz")

	if _, err := os.Stat(layerPath); err == nil {
		logf("  Layer cached: %s", layerPath)
		return layerPath, nil
	}

	// Download layer
	registryURL := c.getRegistryURL(ref.Registry)
	url := fmt.Sprintf("%s/v2/%s/blobs/%s", registryURL, ref.Repository, desc.Digest)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}

	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download layer failed: %s", resp.Status)
	}

	// Write to temp file then rename
	tmpPath := layerPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}

	// Hash while downloading to verify
	hasher := sha256.New()
	written, err := io.Copy(f, io.TeeReader(resp.Body, hasher))
	f.Close()
	if err != nil {
		os.Remove(tmpPath)
		return "", err
	}

	// Verify hash
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != digestHash {
		os.Remove(tmpPath)
		return "", fmt.Errorf("layer hash mismatch: expected %s, got %s", digestHash, actualHash)
	}

	// Rename to final path
	if err := os.Rename(tmpPath, layerPath); err != nil {
		os.Remove(tmpPath)
		return "", err
	}

	logf("  Downloaded %d bytes", written)
	return layerPath, nil
}

// getRegistryURL returns the API URL for a registry.
func (c *OCIClient) getRegistryURL(registry string) string {
	if registry == "docker.io" {
		return "https://registry-1.docker.io"
	}
	if !strings.HasPrefix(registry, "http") {
		return "https://" + registry
	}
	return registry
}

// writeJSON writes an object as JSON to a file.
func writeJSON(path string, v interface{}) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// ExtractLayers extracts OCI layers to a directory.
func ExtractLayers(layerPaths []string, destDir string) error {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return err
	}

	for i, layerPath := range layerPaths {
		logf("Extracting layer %d/%d", i+1, len(layerPaths))
		if err := extractTarGz(layerPath, destDir); err != nil {
			return fmt.Errorf("extract layer %s: %w", layerPath, err)
		}
	}

	return nil
}

// extractTarGz extracts a gzipped tar archive, handling OCI whiteouts.
func extractTarGz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()

	// Detect if gzipped
	var reader io.Reader = f

	// Try to read gzip header
	header := make([]byte, 2)
	if _, err := f.Read(header); err != nil {
		return err
	}
	f.Seek(0, 0)

	// Check for gzip magic number
	if header[0] == 0x1f && header[1] == 0x8b {
		gzr, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gzr.Close()
		reader = gzr
	}

	return extractTar(reader, dest)
}

// extractTar extracts a tar archive, handling OCI whiteouts.
func extractTar(r io.Reader, dest string) error {
	tr := tar.NewReader(r)

	// Track opaque whiteouts to skip processing if needed (basic implementation)
	// In a full implementation, we might need more complex tracking.

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		// Handle OCI Whiteouts
		// 1. Opaque whiteout: .wh..wh..opq
		// 2. Explicit whiteout: .wh.filename

		baseName := filepath.Base(header.Name)
		dirName := filepath.Dir(header.Name)

		if baseName == ".wh..wh..opq" {
			// Opaque whiteout: remove contents of this directory from lower layers.
			targetDir, err := secureTarPath(dest, dirName)
			if err != nil {
				return err
			}
			// Remove all files in targetDir
			entries, err := os.ReadDir(targetDir)
			if err == nil {
				for _, entry := range entries {
					os.RemoveAll(filepath.Join(targetDir, entry.Name()))
				}
			}
			continue
		}

		if strings.HasPrefix(baseName, ".wh.") {
			// Explicit whiteout
			toDelete := strings.TrimPrefix(baseName, ".wh.")
			target, err := secureTarPath(dest, filepath.Join(dirName, toDelete))
			if err != nil {
				return err
			}
			if err := os.RemoveAll(target); err != nil && !os.IsNotExist(err) {
				// Don't error if it doesn't exist, but maybe warn
				logf("Warning: failed to handle whiteout for %s: %v", target, err)
			}
			continue
		}

		// Normal file extraction (secureTarPath validates against path traversal)
		target, err := secureTarPath(dest, header.Name)
		if err != nil {
			return err
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := mkdirTarDir(dest, header.Name, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			// Ensure parent dir exists
			if err := mkdirTarParent(dest, header.Name); err != nil {
				return err
			}
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return err
			}
			f, err := os.Create(target)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			f.Close()
			// Apply permissions
			os.Chmod(target, os.FileMode(header.Mode))
		case tar.TypeSymlink:
			if err := mkdirTarParent(dest, header.Name); err != nil {
				return err
			}
			// Remove if exists
			os.Remove(target)
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			if err := mkdirTarParent(dest, header.Name); err != nil {
				return err
			}
			os.Remove(target)
			// Hard link target is relative to root of tar — resolve relative to dest.
			linkTarget, err := secureTarPath(dest, header.Linkname)
			if err != nil {
				return err
			}
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}
		}
	}

	return nil
}
