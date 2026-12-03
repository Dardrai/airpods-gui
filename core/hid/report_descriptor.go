package hid

// The dongle's control collection is the vendor usage page 0xff31 with usage 1. Firmware built
// with head tracking (0.1.70 and newer) adds a second HID interface on the same usage page with
// usage 3 for motion reports; it shares the USB serial, so it must not count as a dongle.
const (
	usagePageVendor       = 0xff31
	usageVendorControl    = 1
	reportItemLong        = 0xfe
	reportItemTagMask     = 0xfc // tag and type, without the size bits
	reportItemSizeMask    = 0x03
	reportItemUsagePage   = 0x04 // global Usage Page
	reportItemUsage       = 0x08 // local Usage
	reportItemCollect     = 0xa0 // main Collection
	reportItemEndCollect  = 0xc0 // main End Collection
	reportItemMainType    = 0x00 // the type bits of a main item, whose end clears the local usages
	reportItemTypeMask    = 0x0c
	collectionApplication = 0x01
)

// hasControlCollection tells whether a HID report descriptor holds the dongle's control
// collection among its top-level application collections. A descriptor it cannot follow to the
// end counts as not holding it.
func hasControlCollection(descriptor []byte) bool {
	var usagePage uint32
	var usages []uint32
	depth := 0
	for position := 0; position < len(descriptor); {
		prefix := descriptor[position]
		if prefix == reportItemLong {
			if position+2 >= len(descriptor) {
				return false
			}
			position += 3 + int(descriptor[position+1])
			continue
		}
		size := int(prefix & reportItemSizeMask)
		if size == 3 {
			size = 4
		}
		if position+1+size > len(descriptor) {
			return false
		}
		var data uint32
		for index := 0; index < size; index++ {
			data |= uint32(descriptor[position+1+index]) << (8 * index)
		}
		position += 1 + size
		switch prefix & reportItemTagMask {
		case reportItemUsagePage:
			usagePage = data
		case reportItemUsage:
			if size < 4 {
				data |= usagePage << 16
			}
			usages = append(usages, data)
		case reportItemCollect:
			if depth == 0 && data == collectionApplication && len(usages) > 0 &&
				usages[0] == usagePageVendor<<16|usageVendorControl {
				return true
			}
			depth++
		case reportItemEndCollect:
			depth--
		}
		if prefix&reportItemTypeMask == reportItemMainType {
			usages = usages[:0]
		}
	}
	return false
}
