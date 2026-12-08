package app

import (
	"encoding/json"
	"os"
	"reflect"
	"sync"
	"time"
)

// The daemon reads whole directories of records several times a second (every ticket, job, agent, question and
// message: claiming, the lanes, the heavy slots, the board, the answerers), and a repository keeps every record it
// ever made. Decoding them all each time kept the daemon near a full core. readJSON therefore keeps each file's
// decoded value, keyed by path and type, and decodes the file again only when its size or modification time
// changes. Every caller gets its own deep copy, so changing what it read changes nothing kept.
//
// A file read within racyWindow of its modification time is decoded again on every read until it is not: a second
// write inside one timestamp tick can keep both the size and the time (git's "racy" rule). writeJSON writes a new
// file and renames it, so every change shows as a new time.
const racyWindow = 2 * time.Second

// jsonUnused is how long a kept value stays without being read; a sweep every jsonUnused drops the rest.
const jsonUnused = 10 * time.Minute

type cacheKey struct {
	path string
	typ  reflect.Type
}

type cachedJSON struct {
	size int64
	mod  time.Time
	racy bool
	used time.Time
	v    reflect.Value // the decoded value, never handed out
}

var jsonCache = struct {
	sync.Mutex
	m     map[cacheKey]*cachedJSON
	swept time.Time
}{m: map[cacheKey]*cachedJSON{}}

// readJSON decodes the JSON file at path into v. Into a zero value it reads through the cache; into a value that
// already holds something (defaults the file overlays) it decodes the file as json.Unmarshal would.
func readJSON(path string, v any) error {
	dst := reflect.ValueOf(v)
	if dst.Kind() != reflect.Pointer || dst.IsNil() || !dst.Elem().IsZero() {
		return decodeFile(path, v)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	key, now := cacheKey{path, dst.Type()}, time.Now()
	jsonCache.Lock()
	c := jsonCache.m[key]
	hit := c != nil && !c.racy && c.size == info.Size() && c.mod.Equal(info.ModTime())
	if hit {
		c.used = now
		dst.Elem().Set(c.v)
	}
	jsonCache.Unlock()
	if hit {
		deepen(dst.Elem())
		return nil
	}
	fresh := reflect.New(dst.Type().Elem())
	if err := decodeFile(path, fresh.Interface()); err != nil {
		return err
	}
	dst.Elem().Set(fresh.Elem())
	deepen(dst.Elem())
	jsonCache.Lock()
	jsonCache.m[key] = &cachedJSON{info.Size(), info.ModTime(), time.Since(info.ModTime()) < racyWindow, now, fresh.Elem()}
	if now.Sub(jsonCache.swept) > jsonUnused {
		jsonCache.swept = now
		for k, c := range jsonCache.m {
			if now.Sub(c.used) > jsonUnused {
				delete(jsonCache.m, k)
			}
		}
	}
	jsonCache.Unlock()
	return nil
}

func decodeFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// deepen gives v its own copy of every slice, map, pointer and interface value it reaches through settable
// fields. It works by reflection, so a field added to a record is copied without being named here. Unexported
// fields (time.Time's location among them) keep what the value copy gave them.
func deepen(v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				deepen(f)
			}
		}
	case reflect.Array:
		if !flat(v.Type().Elem()) {
			for i := 0; i < v.Len(); i++ {
				deepen(v.Index(i))
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		n := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(n, v)
		if !flat(v.Type().Elem()) {
			for i := 0; i < n.Len(); i++ {
				deepen(n.Index(i))
			}
		}
		v.Set(n)
	case reflect.Map:
		if v.IsNil() {
			return
		}
		n := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			val := reflect.New(v.Type().Elem()).Elem()
			val.Set(it.Value())
			deepen(val)
			n.SetMapIndex(it.Key(), val)
		}
		v.Set(n)
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return
		}
		e := v.Elem()
		if v.Kind() == reflect.Pointer {
			n := reflect.New(e.Type())
			n.Elem().Set(e)
			deepen(n.Elem())
			v.Set(n)
			return
		}
		n := reflect.New(e.Type()).Elem()
		n.Set(e)
		deepen(n)
		v.Set(n)
	}
}

// flat reports a type with nothing in it to copy beyond its value: numbers, booleans and strings.
func flat(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return true
	}
	return false
}
