package settings

import (
	"fmt"
	"os"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"
)

// TelegramFile is the telegram: section of the node's file as it is now:
// it reads the file on every call, so a group the admin allowed a moment
// ago is seen at once (R-DLV-17).
type TelegramFile struct {
	Path string
}

// Groups reads the file and returns telegram.groups; a missing file has
// none. The whole file is checked, as at start.
func (f TelegramFile) Groups() ([]Group, error) {
	file, err := LoadOptional(f.Path, os.ReadFile)
	if err != nil {
		return nil, err
	}
	return file.Telegram.Groups, nil
}

// SetGroup writes g as the line of g.Chat under telegram.groups, adding it
// at the end when it is missing. The sensors on the line stay as they are:
// SetGroupCells changes them. The rest of the file keeps its comments
// and order.
func (f TelegramFile) SetGroup(g Group) error {
	if key, reason := g.check(); reason != "" {
		return fmt.Errorf("settings: group %d: %s %s", g.Chat, key, reason)
	}
	return editDoc(f.Path, func(doc *yaml.Node) error {
		seq, err := groupsNode(doc)
		if err != nil {
			return err
		}
		item := groupLine(seq, g.Chat)
		if item == nil {
			item = &yaml.Node{Kind: yaml.MappingNode, Tag: tagMap}
			seq.Content = append(seq.Content, item)
		}
		setScalar(item, "chat", strconv.FormatInt(g.Chat, 10), tagInt)
		setScalar(item, "name", g.Name, tagStr)
		setScalar(item, "role", g.Role, tagStr)
		return nil
	})
}

// SetGroupCells writes the sensors the group of chat may read; none removes
// the key. A chat that is not listed is an error: a group is connected
// before anything is shown to it.
func (f TelegramFile) SetGroupCells(chat int64, ids []string) error {
	if reason := checkCells(ids); reason != "" {
		return fmt.Errorf("settings: group %d: cells %s", chat, reason)
	}
	return editDoc(f.Path, func(doc *yaml.Node) error {
		seq, err := groupsNode(doc)
		if err != nil {
			return err
		}
		item := groupLine(seq, chat)
		if item == nil {
			return fmt.Errorf("settings: group %d is not connected", chat)
		}
		if len(ids) == 0 {
			if v, at := field(item, "cells"); v != nil {
				item.Content = slices.Delete(item.Content, at, at+2)
			}
			return nil
		}
		list, err := child(item, "cells", yaml.SequenceNode, tagSeq)
		if err != nil {
			return err
		}
		list.Content = nil
		for _, id := range ids {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: tagStr, Value: id})
		}
		return nil
	})
}

// RemoveGroup drops the line of chat from telegram.groups; a chat that is
// not listed is not an error.
func (f TelegramFile) RemoveGroup(chat int64) error {
	return editDoc(f.Path, func(doc *yaml.Node) error {
		seq, err := groupsNode(doc)
		if err != nil {
			return err
		}
		line := groupLine(seq, chat)
		for i, item := range seq.Content {
			if item == line {
				seq.Content = append(seq.Content[:i], seq.Content[i+1:]...)
				break
			}
		}
		return nil
	})
}

// groupsNode finds telegram.groups, creating the document, the mapping
// and the keys as needed.
func groupsNode(doc *yaml.Node) (*yaml.Node, error) {
	root, err := rootOf(doc)
	if err != nil {
		return nil, err
	}
	tg, err := child(root, "telegram", yaml.MappingNode, tagMap)
	if err != nil {
		return nil, err
	}
	seq, err := child(tg, "groups", yaml.SequenceNode, tagSeq)
	if err != nil {
		return nil, err
	}
	seq.Style &^= yaml.FlowStyle // a flow list would put every group on one line
	return seq, nil
}

// child is the value of key in mapping m, added empty when it is missing
// or null ("groups:" with every line commented out).
func child(m *yaml.Node, key string, kind yaml.Kind, tag string) (*yaml.Node, error) {
	if v, _ := field(m, key); v != nil {
		if v.Kind == yaml.ScalarNode && v.Tag == tagNull {
			*v = yaml.Node{Kind: kind, Tag: tag, HeadComment: v.HeadComment, LineComment: v.LineComment}
		}
		if v.Kind != kind {
			return nil, fmt.Errorf("%s: %s has the wrong shape", FileName, key)
		}
		return v, nil
	}
	v := &yaml.Node{Kind: kind, Tag: tag}
	m.Content = append(m.Content, plain(key), v)
	return v, nil
}

// groupLine is the line of chat in the sequence; nil when there is none.
func groupLine(seq *yaml.Node, chat int64) *yaml.Node {
	want := strconv.FormatInt(chat, 10)
	for _, item := range seq.Content {
		if v, _ := field(item, "chat"); v != nil && v.Value == want {
			return item
		}
	}
	return nil
}

// setScalar sets key of the mapping item to value, adding the key when it
// is missing.
func setScalar(item *yaml.Node, key, value, tag string) {
	if v, _ := field(item, key); v != nil {
		v.Kind, v.Tag, v.Value, v.Style = yaml.ScalarNode, tag, value, 0
		return
	}
	item.Content = append(item.Content, plain(key), &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
}
