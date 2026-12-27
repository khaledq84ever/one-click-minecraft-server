package main

import (
	"context"
	"fmt"
)

var manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

// latestRelease uses fetchJSON, or fetchOnce when nobody should wait for it.
func latestRelease(ctx context.Context, fetch func(ctx context.Context, what, rawURL string, out any) error) (state, error) {
	var m struct {
		Latest   struct{ Release string }
		Versions []struct{ ID, URL string }
	}
	if err := fetch(ctx, "the Minecraft version list", manifestURL, &m); err != nil {
		return state{}, err
	}
	for _, v := range m.Versions {
		if v.ID != m.Latest.Release || v.ID == "" {
			continue
		}
		var d struct {
			JavaVersion struct{ MajorVersion int }
			Downloads   struct {
				Server struct {
					URL, SHA1 string
					Size      int64
				}
			}
		}
		if err := fetch(ctx, "the Minecraft "+v.ID+" details", v.URL, &d); err != nil {
			return state{}, err
		}
		s := d.Downloads.Server
		if s.URL == "" || s.SHA1 == "" || s.Size <= 0 || d.JavaVersion.MajorVersion <= 0 {
			return state{}, fmt.Errorf("Mojang's details for Minecraft %s have no usable server download", v.ID)
		}
		return state{Minecraft: v.ID, JavaMajor: d.JavaVersion.MajorVersion, JarURL: s.URL, JarSHA1: s.SHA1, JarSize: s.Size}, nil
	}
	return state{}, fmt.Errorf("Mojang's version list does not contain its latest release %q", m.Latest.Release)
}
