package quota

import "testing"

// The 3D models are typed by their extension in mounted spaces and by the
// rules on types, as internal/preview names them.
func TestMimeFromNameKnowsTheModels(t *testing.T) {
	for name, want := range map[string]string{
		"cube.stl": "model/stl", "CUBE.OBJ": "model/obj", "part.3mf": "model/3mf",
		"scene.gltf": "model/gltf+json", "scene.GLB": "model/gltf-binary",
	} {
		if got := MimeFromName(name); got != want {
			t.Errorf("MimeFromName(%q) = %q, want %q", name, got, want)
		}
	}
	models := []Rule{rule(1, ScopeServer, 0, KindMime, "model/*", EffectDeny)}
	if ok, _ := FileTypeAllowed(models, "a.stl", MimeFromName("a.stl"), Place{}); ok {
		t.Error("a rule on model/* let an STL through")
	}
}
