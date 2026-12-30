package wxbridge

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const nativeStagePrefix = ".wxbridge/xfer/out/"
const nativeSendQueue = ".wxbridge/sendq.json"

var stageFolder = regexp.MustCompile("^[a-f0-9]{12}$")
var queueID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,120}$")
var reservedLeaf = regexp.MustCompile("(?i)^(con|prn|aux|nul|conin[$]|conout[$]|com[0-9¹²³]|lpt[0-9¹²³])$")

func nativeSafeName(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	return VisibleOutputName(name) && validTreeLeaf(name) &&
		!reservedLeaf.MatchString(strings.TrimRight(stem, " ")) &&
		!strings.ContainsAny(name, "<>|\"?*") && !strings.ContainsRune(name, utf8.RuneError)
}

func stageUser(user string) bool {
	return homeFolder.MatchString(user) && validTreeLeaf(user)
}

// ValidateNativeMedia repeats the ordinary outbound name, content and
// media checks. A queued path or an extension alone proves nothing.
func ValidateNativeMedia(f Attachment, media string) bool {
	return validStageMedia(f, media, false)
}

func validStageMedia(f Attachment, media string, legacy bool) bool {
	if !nativeSafeName(f.Name) || len(f.Data) > NativeStageLimit {
		return false
	}
	actual, reason, _ := checkOutputVersion(f, legacy)
	return reason == "" && actual == media
}

// PutNativeStage writes to the explicit synthetic tree only. Its return
// value is a Linux path for sendq.json, never a host operating system path.
func PutNativeStage(tree BridgeTree, user, folder, media string, f Attachment) (string, error) {
	if tree == nil || !stageUser(user) || !stageFolder.MatchString(folder) || !ValidateNativeMedia(f, media) {
		return "", ErrStoreUnsafe
	}
	dir := nativeStagePrefix + folder
	key := dir + "/" + f.Name
	budget := bridgeLayout.budget()
	left := NativeStageLimit - len(f.Data)
	for key, v := range tree {
		if strings.EqualFold(path.Dir(key), dir) {
			return "", ErrStoreUnsafe
		}
		if !budget.add(key, len(v)) {
			return "", ErrStoreLimit
		}
		if strings.HasPrefix(key, nativeStagePrefix) {
			left -= len(v)
		}
	}
	if left < 0 || len(tree) >= 200 || !budget.add(key, len(f.Data)) {
		return "", ErrStoreLimit
	}
	tree[key] = bytes.Clone(f.Data)
	return "/home/" + user + "/" + key, nil
}

// Parse by exact components, before any path normalization. In particular
// reject absolute redirects, dot segments, duplicate separators and devices.
func stageKey(user, logical, name string) (string, string, bool) {
	parts := strings.Split(logical, "/")
	if len(parts) != 8 || parts[0] != "" || parts[1] != "home" || !stageUser(parts[2]) ||
		user != "" && user != parts[2] || parts[3] != ".wxbridge" || parts[4] != "xfer" ||
		parts[5] != "out" || !stageFolder.MatchString(parts[6]) || parts[7] != name || !nativeSafeName(name) {
		return "", "", false
	}
	return nativeStagePrefix + parts[6] + "/" + name, parts[2], true
}

// ReadNativeStage returns a detached copy from an already validated tree.
// A standalone bridge may omit its expected user. A host must supply it.
func ReadNativeStage(tree BridgeTree, user, logical, name, media string) (Attachment, error) {
	return ReadRecordedStage(tree, user, logical, name, media, false)
}

// ReadRecordedStage permits old file classification only while reconstructing
// history. Callers must recheck pending attachments before live delivery.
func ReadRecordedStage(tree BridgeTree, user, logical, name, media string, legacy bool) (Attachment, error) {
	key, _, ok := stageKey(user, logical, name)
	f := Attachment{Name: name, Data: tree[key]}
	if !ok || !validStageMedia(f, media, legacy) {
		return Attachment{}, ErrStoreUnsafe
	}
	f.Data = bytes.Clone(f.Data)
	return f, nil
}

// ValidateNativeStages enforces one queue row per staged folder and vice
// versa. Recipient authorization (including a legacy omitted "to") must
// still be checked against the active roster by the caller.
func ValidateNativeStages(tree BridgeTree, user string) error {
	return ValidateRecordedStages(tree, user, false)
}

// ValidateRecordedStages checks the queue as recorded at the start of a
// transcript. Folder ownership and path checks do not depend on revision.
func ValidateRecordedStages(tree BridgeTree, user string, legacy bool) error {
	if user != "" && !stageUser(user) {
		return ErrStoreUnsafe
	}
	folders := map[string]string{}
	ids := map[string]bool{}
	left := NativeStageLimit
	if raw, exists := tree[nativeSendQueue]; exists {
		err := nativeRows(raw, 256, func(f map[string]json.RawMessage) bool {
			for k := range f {
				switch strings.ToLower(k) {
				case "id", "kind", "text", "to", "media", "path":
					if k != strings.ToLower(k) {
						return false
					}
				}
			}
			id := peerString(f["id"])
			if id != "" {
				if ids[id] {
					return false
				}
				ids[id] = true
			}
			if peerString(f["kind"]) != "file" {
				return f["path"] == nil && f["media"] == nil
			}
			if !queueID.MatchString(id) {
				return false
			}
			if to, ok := f["to"]; ok {
				if !validLabel(peerString(to)) {
					return false
				}
				delete(f, "to")
			}
			if len(f) != 5 {
				return false
			}
			name := peerString(f["text"])
			key, owner, ok := stageKey(user, peerString(f["path"]), name)
			folder := path.Dir(key)
			left -= len(tree[key])
			if !ok || left < 0 || folders[folder] != "" || !validStageMedia(Attachment{Name: name, Data: tree[key]}, peerString(f["media"]), legacy) {
				return false
			}
			user = owner
			folders[folder] = key
			return true
		})
		if err != nil {
			return err
		}
	}
	for k := range tree {
		if strings.HasPrefix(k, ".wxbridge/xfer/") && folders[path.Dir(k)] != k {
			return ErrStoreUnsafe
		}
	}
	return nil
}

// Validate each communication area's private queue against its own tree.
// Alias checks at the filesystem layer still apply independently.
func validateOutfileTrees(tree BridgeTree, host, legacy bool) error {
	if !host {
		return ValidateRecordedStages(tree, "", legacy)
	}
	routes := map[string]BridgeTree{}
	for k, v := range tree {
		if !strings.HasPrefix(k, "home/") {
			continue
		}
		user, key, ok := strings.Cut(strings.TrimPrefix(k, "home/"), "/")
		if !ok || key != nativeSendQueue && !strings.HasPrefix(key, nativeStagePrefix) {
			continue
		}
		if routes[user] == nil {
			routes[user] = BridgeTree{}
		}
		routes[user][key] = v
	}
	for user, route := range routes {
		if err := ValidateRecordedStages(route, user, legacy); err != nil {
			return err
		}
	}
	return nil
}
