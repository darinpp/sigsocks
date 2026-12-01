// Package menubar shows a menu in the macOS menu bar, using the Objective-C
// runtime through purego instead of cgo.
//
// AppKit must run on the process's first thread, so New and Run have to be
// called from the main goroutine. This package locks it to that thread.
package menubar

import (
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func init() {
	// Package initialization runs on the main goroutine, so this keeps it on
	// the main thread for good.
	runtime.LockOSThread()
}

const (
	appKitPath     = "/System/Library/Frameworks/AppKit.framework/AppKit"
	foundationPath = "/System/Library/Frameworks/Foundation.framework/Foundation"

	activationPolicyAccessory = 1  // NSApplicationActivationPolicyAccessory: no Dock icon
	variableStatusItemLength  = -1 // NSVariableStatusItemLength
)

// Item is a menu entry.
type Item struct {
	Title string
	// Action runs, on its own goroutine, when the item is chosen.
	Action func()
}

// Config describes the menu.
type Config struct {
	// Title is a disabled line at the top of the menu, e.g. "LibreWolf via sigsocks".
	Title string
	// Items follow the title. An Item with no Title is a separator.
	Items []Item
}

// Menu is a status item in the menu bar.
type Menu struct {
	app  objc.ID
	item objc.ID // the status item, held so it isn't released
}

var (
	// actions are the handlers of the items of the menu, by NSMenuItem tag.
	// There is only one menu per process.
	mu      sync.Mutex
	actions []func()
)

// New puts the menu in the menu bar. It fails, without side effects that
// matter, if AppKit can't be used, e.g. when there's no window server.
func New(cfg Config) (m *Menu, err error) {
	defer func() {
		if r := recover(); r != nil {
			m, err = nil, fmt.Errorf("%v", r)
		}
	}()
	for _, path := range []string{foundationPath, appKitPath} {
		if _, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return nil, err
		}
	}

	class := func(name string) objc.ID {
		c := objc.GetClass(name)
		if c == 0 {
			panic("Objective-C class " + name + " not found")
		}
		return objc.ID(c)
	}
	sel := objc.RegisterName
	str := func(s string) objc.ID { return class("NSString").Send(sel("stringWithUTF8String:"), s) }

	// Objects made here are autoreleased into this pool, which is never
	// drained: the menu lives as long as the process does.
	class("NSAutoreleasePool").Send(sel("new"))

	target, err := registerTarget()
	if err != nil {
		return nil, err
	}

	app := class("NSApplication").Send(sel("sharedApplication"))
	if app == 0 {
		return nil, errors.New("no NSApplication")
	}
	app.Send(sel("setActivationPolicy:"), activationPolicyAccessory)

	bar := class("NSStatusBar").Send(sel("systemStatusBar"))
	item := bar.Send(sel("statusItemWithLength:"), float64(variableStatusItemLength))
	if item == 0 {
		return nil, errors.New("no status item")
	}
	item.Send(sel("retain"))
	button := item.Send(sel("button"))
	icon := class("NSImage").Send(sel("imageWithSystemSymbolName:accessibilityDescription:"), str("lock.shield"), str("sigsocks"))
	if icon != 0 {
		icon.Send(sel("setTemplate:"), true)
		button.Send(sel("setImage:"), icon)
	} else {
		button.Send(sel("setTitle:"), str("sigsocks"))
	}

	menu := class("NSMenu").Send(sel("new"))
	menu.Send(sel("setAutoenablesItems:"), false)
	if cfg.Title != "" {
		header := menu.Send(sel("addItemWithTitle:action:keyEquivalent:"), str(cfg.Title), objc.SEL(0), str(""))
		header.Send(sel("setEnabled:"), false)
	}
	mu.Lock()
	actions = actions[:0]
	for _, it := range cfg.Items {
		if it.Title == "" {
			menu.Send(sel("addItem:"), class("NSMenuItem").Send(sel("separatorItem")))
			continue
		}
		mi := menu.Send(sel("addItemWithTitle:action:keyEquivalent:"), str(it.Title), sel("menuAction:"), str(""))
		mi.Send(sel("setTarget:"), target)
		mi.Send(sel("setTag:"), len(actions))
		actions = append(actions, it.Action)
	}
	mu.Unlock()
	item.Send(sel("setMenu:"), menu)

	return &Menu{app: app, item: item}, nil
}

// Run handles the menu until the process exits. It must be called from the
// main goroutine, and only returns if AppKit stops its loop.
func (m *Menu) Run() {
	m.app.Send(objc.RegisterName("run"))
}

// registerTarget makes the Objective-C object whose menuAction: method the
// menu items call.
func registerTarget() (objc.ID, error) {
	class, err := objc.RegisterClass("SigsocksMenuTarget", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
		Cmd: objc.RegisterName("menuAction:"),
		Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) {
			tag := int(objc.Send[int64](sender, objc.RegisterName("tag")))
			mu.Lock()
			var fn func()
			if tag >= 0 && tag < len(actions) {
				fn = actions[tag]
			}
			mu.Unlock()
			if fn != nil {
				go fn() // not on the main thread, which must keep the menu responsive
			}
		},
	}})
	if err != nil {
		return 0, err
	}
	return objc.ID(class).Send(objc.RegisterName("new")), nil
}
