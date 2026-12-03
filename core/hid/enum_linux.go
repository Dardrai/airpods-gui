//go:build linux

package hid

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// rawNode is the part of a hidraw node that enumeration needs.
type rawNode interface {
	info() (vid, pid uint16, err error)
	uniq() (string, error)
	descriptor() ([]byte, error)
	close()
}

type fdNode int

func (n fdNode) info() (uint16, uint16, error) {
	var raw struct {
		bustype  uint32
		vid, pid uint16
	}
	if _, err := ioctl(int(n), hidiocGRawInfo, unsafe.Pointer(&raw)); err != nil {
		return 0, 0, err
	}
	return raw.vid, raw.pid, nil
}

func (n fdNode) uniq() (string, error) {
	var buf [256]byte
	if _, err := ioctl(int(n), hidiocGRawUniq, unsafe.Pointer(&buf)); err != nil {
		return "", err
	}
	value, _, _ := bytes.Cut(buf[:], []byte{0})
	return strings.ToValidUTF8(string(value), "�"), nil
}

func (n fdNode) descriptor() ([]byte, error) {
	var size int32
	if _, err := ioctl(int(n), hidiocGRawDescriptorSize, unsafe.Pointer(&size)); err != nil {
		return nil, err
	}
	var raw struct {
		size  uint32
		value [hidMaxDescriptorSize]byte
	}
	raw.size = uint32(min(max(size, 0), hidMaxDescriptorSize))
	if _, err := ioctl(int(n), hidiocGRawDescriptor, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	return raw.value[:raw.size], nil
}

func (n fdNode) close() { syscall.Close(int(n)) }

// isControlNode tells whether an open node of the dongle is its control interface rather
// than the motion interface that head-tracking firmware adds with the same serial.
func isControlNode(node rawNode) (bool, error) {
	descriptor, err := node.descriptor()
	if err != nil {
		return false, err
	}
	return hasControlCollection(descriptor), nil
}

// selectNodes keeps matching nodes: a node that cannot be opened or queried is
// skipped silently; the serial is only required to be readable when filtering by it.
func selectNodes(paths []string, serial string, open func(string) (rawNode, error)) (rawNode, string, error) {
	type match struct {
		node   rawNode
		serial string
	}
	var found []match
	for _, path := range paths {
		node, err := open(path)
		if err != nil {
			continue
		}
		vid, pid, err := node.info()
		if err != nil || !isProduct(vid, pid) {
			node.close()
			continue
		}
		if control, err := isControlNode(node); err != nil || !control {
			node.close()
			continue
		}
		unique, err := node.uniq()
		if serial != "" && (err != nil || unique != serial) {
			node.close()
			continue
		}
		found = append(found, match{node, unique})
	}
	chosen, err := exactlyOne(found, func(m match) { m.node.close() },
		"Expected exactly one matching Pico HID interface (CAFE:4015/4005)")
	if err != nil {
		return nil, "", err
	}
	return chosen.node, chosen.serial, nil
}

// ueventIDs reads the vendor and product from a hidraw node's sysfs uevent text,
// whose HID_ID line reads like HID_ID=0003:0000CAFE:00004015.
func ueventIDs(uevent string) (vid, pid uint16, ok bool) {
	for _, line := range strings.Split(uevent, "\n") {
		value, found := strings.CutPrefix(line, "HID_ID=")
		if !found {
			continue
		}
		parts := strings.Split(value, ":")
		if len(parts) != 3 {
			return 0, 0, false
		}
		v, errV := strconv.ParseUint(parts[1], 16, 32)
		p, errP := strconv.ParseUint(parts[2], 16, 32)
		if errV != nil || errP != nil || v > 0xffff || p > 0xffff {
			return 0, 0, false
		}
		return uint16(v), uint16(p), true
	}
	return 0, 0, false
}

// deniedDongle returns the first node that could not be opened but that sysfs, which
// needs no permission on the node, identifies as the dongle.
func deniedDongle(denied []string, readSysfs sysfsReader) string {
	for _, path := range denied {
		uevent, err := readSysfs(filepath.Base(path), sysfsUevent)
		if err != nil {
			continue
		}
		if vid, pid, ok := ueventIDs(uevent); ok && isProduct(vid, pid) && !sysfsIsMotionNode(filepath.Base(path), readSysfs) {
			return path
		}
	}
	return ""
}

// sysfsReader reads one file of a hidraw node's device directory in sysfs, which needs no
// permission on the node itself.
type sysfsReader func(node, file string) (string, error)

const (
	sysfsUevent           = "uevent"
	sysfsReportDescriptor = "report_descriptor"
)

func readSysfs(node, file string) (string, error) {
	data, err := os.ReadFile(filepath.Join("/sys/class/hidraw", node, "device", file))
	return string(data), err
}

// sysfsIsMotionNode tells whether sysfs shows a node of the dongle to be the motion interface.
// An unreadable descriptor leaves the node counted as the dongle.
func sysfsIsMotionNode(node string, readSysfs sysfsReader) bool {
	descriptor, err := readSysfs(node, sysfsReportDescriptor)
	return err == nil && !hasControlCollection([]byte(descriptor))
}

// permissionError says what to do about a dongle that may not be opened; errors.Is still finds
// os.ErrPermission in it.
func permissionError(node string) error {
	return systemError(fmt.Sprintf("found %s but no permission to open it; install the AirPods udev rule; see the docs", node), os.ErrPermission, nil)
}

// ueventUniq reads the USB serial from a hidraw node's sysfs uevent text.
func ueventUniq(uevent string) string {
	for _, line := range strings.Split(uevent, "\n") {
		if value, found := strings.CutPrefix(line, "HID_UNIQ="); found {
			return value
		}
	}
	return ""
}

// listNodes finds every node of a dongle. Sysfs needs no permission on the node, so it
// still names a dongle that cannot be opened. A node counts as openable when Open would
// accept it.
func listNodes(paths []string, open func(string) (rawNode, error), readSysfs sysfsReader) []Info {
	var found []Info
	for _, path := range paths {
		info, ok := describeNode(path, open, readSysfs)
		if ok {
			found = append(found, info)
		}
	}
	return found
}

func describeNode(path string, open func(string) (rawNode, error), readSysfs sysfsReader) (Info, bool) {
	node, openErr := open(path)
	if openErr == nil {
		defer node.close()
		vid, pid, err := node.info()
		if err == nil {
			if !isProduct(vid, pid) {
				return Info{}, false
			}
			control, err := isControlNode(node)
			if err == nil && !control {
				return Info{}, false
			}
			info := Info{Path: path, PID: pid, Openable: err == nil}
			if err != nil {
				info.Err = osError(err)
			}
			serial, err := node.uniq()
			if err != nil {
				uevent, _ := readSysfs(filepath.Base(path), sysfsUevent)
				serial = ueventUniq(uevent)
			}
			info.Serial = serial
			return info, true
		}
		openErr = osError(err)
	} else if errors.Is(openErr, os.ErrPermission) {
		openErr = permissionError(path)
	} else {
		openErr = osError(openErr)
	}
	uevent, err := readSysfs(filepath.Base(path), sysfsUevent)
	if err != nil {
		return Info{}, false
	}
	vid, pid, ok := ueventIDs(uevent)
	if !ok || !isProduct(vid, pid) || sysfsIsMotionNode(filepath.Base(path), readSysfs) {
		return Info{}, false
	}
	return Info{Path: path, Serial: ueventUniq(uevent), PID: pid, Err: openErr}, true
}

// hidrawNodes is what the real Open and Enumerate look through.
const hidrawNodes = "/dev/hidraw*"

func openFDNode(path string) (rawNode, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return fdNode(fd), nil
}

// Enumerate lists every attached dongle without keeping any of them open. No dongle is
// an empty list, not an error.
func Enumerate() ([]Info, error) {
	return enumerateNodes(hidrawNodes, openFDNode, readSysfs)
}

func enumerateNodes(pattern string, open func(string) (rawNode, error), readSysfs sysfsReader) ([]Info, error) {
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	return listNodes(paths, open, readSysfs), nil
}

// Open finds exactly one hidraw node of the dongle, optionally by USB serial.
func Open(serial string) (Device, error) {
	node, unique, err := openNodes(hidrawNodes, serial, openFDNode, readSysfs)
	if err != nil {
		return nil, err
	}
	return newDevice(int(node.(fdNode)), unique), nil
}

func openNodes(pattern, serial string, open func(string) (rawNode, error), readSysfs sysfsReader) (rawNode, string, error) {
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil, "", err
	}
	var denied []string
	node, unique, err := selectNodes(paths, serial, func(path string) (rawNode, error) {
		node, err := open(path)
		if errors.Is(err, os.ErrPermission) {
			denied = append(denied, path)
		}
		return node, err
	})
	if err != nil {
		if found := deniedDongle(denied, readSysfs); found != "" {
			return nil, "", permissionError(found)
		}
		return nil, "", err
	}
	return node, unique, nil
}
