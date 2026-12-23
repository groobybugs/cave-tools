// Command gen generates blood/cave/src/runtime/locale_table.blood from the
// collation tables compiled into golang.org/x/text/collate v0.43.0.
//
// The Blood port has to reproduce exactly what go/internal/runtime/locale.go
// asks x/text for: collate.New(language.Parse(tag)) with the default options.
// Rather than reimplementing CLDR's builder, this generator reads the packed
// tables the module ships, resolves each explicit rune (expansions, NFKD
// decompositions and contractions included) into its effective collation
// elements, and emits one compact table for the root locale plus per-locale
// deltas. Combining classes are included because x/text reorders combining
// elements while iterating (internal/colltab/iter.go).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	_ "unsafe"

	_ "golang.org/x/text/collate"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

type tableIndex struct {
	lookupOffset, valuesOffset uint32
}

type ctEntry struct {
	L, H, N, I uint8
}

type CE struct {
	p   uint32
	s   uint16
	t   uint8
	ccc uint8
}

// These symbols are the generated tables inside golang.org/x/text/collate.
// The module is pinned in go.mod (v0.43.0); the generator fails loudly if the
// table sizes change.
//
//go:linkname mainCTEntries golang.org/x/text/collate.mainCTEntries
var mainCTEntries [2529]ctEntry

//go:linkname mainLookup golang.org/x/text/collate.mainLookup
var mainLookup [16576]uint16

//go:linkname mainValues golang.org/x/text/collate.mainValues
var mainValues [251456]uint32

//go:linkname mainExpandElem golang.org/x/text/collate.mainExpandElem
var mainExpandElem [46864]uint32

//go:linkname mainContractElem golang.org/x/text/collate.mainContractElem
var mainContractElem [4120]uint32

//go:linkname locales golang.org/x/text/collate.locales
var locales [95]tableIndex

//go:linkname availableLocales golang.org/x/text/collate.availableLocales
var availableLocales string

func lookupRaw(li int, r rune) uint32 {
	if r < 0x80 {
		return mainValues[int(locales[li].valuesOffset)<<6+int(r)]
	}
	b := []byte(string(r))
	c0 := b[0]
	if c0 < 0xC0 {
		return 0
	}
	index0 := mainLookup[int(locales[li].lookupOffset)<<6+int(c0)]
	if c0 < 0xE0 {
		return mainValues[int(index0)<<6+int(b[1])]
	}
	if c0 < 0xF0 {
		i := mainLookup[int(index0)<<6+int(b[1])]
		return mainValues[int(i)<<6+int(b[2])]
	}
	i := mainLookup[int(index0)<<6+int(b[1])]
	i = mainLookup[int(i)<<6+int(b[2])]
	return mainValues[int(i)<<6+int(b[3])]
}

// ctype mirrors colltab.Elem.ctype.
func ctype(ce uint32) int {
	if ce <= 0xAFFFFFFF {
		return 0
	}
	if ce <= 0xDFFFFFFF {
		return 1
	}
	if ce <= 0xEFFFFFFF {
		return 2
	}
	return 3
}

// decodeNormal mirrors colltab.Elem's Primary/Secondary/Tertiary/CCC.
func decodeNormal(ce uint32) CE {
	var out CE
	if ce >= 0x80000000 {
		if ce > 0xA0000000 {
			out.p = 0
		} else {
			out.p = uint32(uint16(ce))
		}
	} else {
		out.p = (ce & 0x3FFFFE00) >> 9
	}
	switch ce & 0xC0000000 {
	case 0x40000000:
		out.s = uint16(uint8(ce))
	case 0x00000000:
		out.s = uint16(0x1c + ((ce >> 5) & 0xF))
	case 0x80000000:
		if ce < 0xA0000000 {
			out.s = 0x20
		} else {
			out.s = uint16((ce >> 8) & 0xFFF)
		}
	case 0xC0000000:
		out.s = 0
	}
	if ce&0x40000000 == 0 {
		if ce&0x80000000 == 0 {
			out.t = uint8(ce & 0x1F)
		} else if ce&0xA0000000 == 0xA0000000 {
			out.t = uint8(ce)
		} else {
			out.t = uint8((ce >> 24) & 0x1F)
		}
	} else if ce&0xC0000000 == 0x40000000 {
		out.t = 2
	}
	if ce&0x80000000 != 0 {
		if ce&0xA0000000 == 0x80000000 {
			out.ccc = uint8(ce >> 16)
		} else {
			out.ccc = uint8(ce >> 20)
		}
	}
	return out
}

func appendExpansion(w []CE, ce uint32) []CE {
	i := int(uint16(ce))
	n := int(mainExpandElem[i])
	i++
	for _, e := range mainExpandElem[i : i+n] {
		w = append(w, decodeNormal(e))
	}
	return w
}

func splitContractIndex(ce uint32) (index, n, offset int) {
	n = int(ce & 0xF)
	ce >>= 4
	index = int(ce & 0xFFF)
	ce >>= 12
	offset = int(ce & 0x1FFF)
	return
}

func implicitPrimary(r rune) uint32 {
	if unicode.Is(unicode.Ideographic, r) {
		if (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0xF900 && r <= 0xFAFF) {
			return uint32(r) + 0x10000
		}
		return uint32(r) + 0x20000
	}
	return uint32(r) + 0x50000
}

func appendNormal(w []CE, ce uint32, r rune) []CE {
	if ce == 0 {
		if r >= 0xAC00 && r <= 0xD7A3 {
			for _, rr := range norm.NFD.String(string(r)) {
				w = append(w, decodeNormal(lookupRaw(0, rr)))
			}
			return w
		}
		ce = 0x40000000 | (implicitPrimary(r) << 9) | 0x20
	}
	return append(w, decodeNormal(ce))
}

// resolveRune resolves lookupRaw(li, r) for a rune that is not a contraction
// start. Contraction starts are resolved with the contraction trie at runtime.
func resolveRune(li int, ce uint32, r rune) []CE {
	switch ctype(ce) {
	case 0:
		if ce == 0 {
			if r >= 0xAC00 && r <= 0xD7A3 {
				var w []CE
				for _, rr := range norm.NFD.String(string(r)) {
					w = append(w, decodeNormal(lookupRaw(li, rr)))
				}
				return w
			}
			ce = 0x40000000 | (implicitPrimary(r) << 9) | 0x20
		}
		return []CE{decodeNormal(ce)}
	case 2:
		return appendExpansion(nil, ce)
	default:
		t1, t2 := uint8(ce), uint8(ce>>8)
		nfkd := norm.NFKD.String(string(r))
		var w []CE
		for _, rr := range nfkd {
			c := lookupRaw(li, rr)
			if ctype(c) == 1 {
				_, _, offset := splitContractIndex(c)
				c = mainContractElem[offset]
			}
			if ctype(c) == 0 {
				w = append(w, decodeNormal(c))
			} else if ctype(c) == 2 {
				w = appendExpansion(w, c)
			} else {
				w = append(w, resolveRune(li, c, rr)...)
			}
		}
		if len(w) > 0 {
			w[0].t = t1
		}
		if len(w) > 1 {
			w[1].t = t2
			for i := 2; i < len(w); i++ {
				w[i].t = 0x1F
			}
		}
		return w
	}
}

func packCE(c CE) uint64 {
	return uint64(c.p)<<32 | uint64(c.ccc)<<24 | uint64(c.s)<<8 | uint64(c.t)
}

func seqKey(seq []CE) string {
	var sb strings.Builder
	for _, c := range seq {
		fmt.Fprintf(&sb, "%08x%04x%02x%02x,", c.p, c.s, c.t, c.ccc)
	}
	return sb.String()
}

const simpleCEFlag uint32 = 0x40000000
const contractionFlag uint32 = 0x80000000

type pool struct {
	elems  []CE
	lookup map[string]uint32
}

// pack writes a CE sequence reference: a single default-valued CE is stored
// inline, a contraction start has bit 31 set, and anything else names a slice
// of ELEM_POOL as offset<<8|count.
func (p *pool) pack(seq []CE) uint32 {
	if len(seq) == 1 {
		c := seq[0]
		if c.p <= 0x1FFFFF && c.s == 0x20 && c.t == 2 && c.ccc == 0 {
			return simpleCEFlag | c.p
		}
	}
	key := seqKey(seq)
	if ref, ok := p.lookup[key]; ok {
		return ref
	}
	off := uint32(len(p.elems))
	if off >= 1<<23 {
		panic("element pool exceeds 23-bit offset")
	}
	if len(seq) >= 1<<8 {
		panic("element sequence exceeds 255 elements")
	}
	p.elems = append(p.elems, seq...)
	ref := off<<8 | uint32(len(seq))
	p.lookup[key] = ref
	return ref
}

func packContraction(ce uint32) uint32 {
	index, n, offset := splitContractIndex(ce)
	if index >= 1<<12 || n >= 1<<4 || offset >= 1<<13 {
		panic("contraction fields exceed their packed width")
	}
	return contractionFlag | (uint32(offset) << 16) | (uint32(n) << 12) | uint32(index)
}

type entry struct {
	code uint32
	ref  uint32
}

func writeArray[T ~uint64 | ~uint32 | ~int64](sb *strings.Builder, name string, typ string, values []T) {
	fmt.Fprintf(sb, "pub const %s: [%s; %d] = [", name, typ, len(values))
	for i, v := range values {
		if i%12 == 0 {
			sb.WriteString("\n    ")
		}
		if typ == "i64" {
			fmt.Fprintf(sb, "%d, ", int64(v))
		} else {
			fmt.Fprintf(sb, "%d, ", uint64(v))
		}
	}
	sb.WriteString("\n]\n\n")
}

func makeStrings(metas []localeMeta, get func(localeMeta) string) []string {
	out := make([]string, len(metas))
	for i, meta := range metas {
		out[i] = get(meta)
	}
	return out
}

func writeStringArray(sb *strings.Builder, name string, values []string) {
	fmt.Fprintf(sb, "pub const %s: [str; %d] = [\n", name, len(values))
	for i, value := range values {
		if i%8 == 0 {
			sb.WriteString("    ")
		}
		fmt.Fprintf(sb, "%q, ", value)
		if i%8 == 7 || i == len(values)-1 {
			sb.WriteString("\n")
		}
	}
	sb.WriteString("]\n\n")
}

type localeMeta struct {
	lang, script, region, co, va string
}

func parseLocaleMeta(tag string) localeMeta {
	parts := strings.Split(tag, "-")
	meta := localeMeta{lang: parts[0]}
	for i := 1; i < len(parts); {
		part := parts[i]
		if part == "u" {
			j := i + 1
			for j < len(parts) && len(parts[j]) != 1 {
				if len(parts[j]) == 2 {
					key := parts[j]
					j++
					value := ""
					if j < len(parts) && len(parts[j]) > 2 {
						value = parts[j]
						j++
					}
					switch key {
					case "co":
						meta.co = value
					case "va":
						meta.va = value
					}
				} else {
					j++
				}
			}
			i = j
			continue
		}
		if part == "x" {
			break
		}
		if len(part) == 4 {
			meta.script = part
		} else if len(part) == 2 || len(part) == 3 {
			if meta.region == "" {
				meta.region = part
			}
		}
		i++
	}
	return meta
}

func findRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "blood", "cave", "package.blood")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "."
		}
		dir = parent
	}
}

func main() {
	outPath := flag.String("out", "", "output .blood path (default: blood/cave/src/runtime/locale_table.blood)")
	flag.Parse()
	if *outPath == "" {
		*outPath = filepath.Join(findRepoRoot(), "blood", "cave", "src", "runtime", "locale_table.blood")
	}
	names := strings.Split(availableLocales, ",")
	if len(names) != len(locales) {
		panic("locale count changed")
	}

	p := &pool{lookup: map[string]uint32{}}
	baseRefs := make(map[rune]uint32)
	var baseEntries []entry
	var contractRefs []uint32
	for _, e := range mainContractElem {
		switch ctype(e) {
		case 0:
			contractRefs = append(contractRefs, p.pack([]CE{decodeNormal(e)}))
		case 2:
			contractRefs = append(contractRefs, p.pack(appendExpansion(nil, e)))
		default:
			panic(fmt.Sprintf("unexpected contraction element type %d", ctype(e)))
		}
	}
	for r := rune(0); r <= 0x10FFFF; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		raw := lookupRaw(0, r)
		if raw == 0 {
			continue
		}
		var ref uint32
		if ctype(raw) == 1 {
			ref = packContraction(raw)
		} else {
			ref = p.pack(resolveRune(0, raw, r))
		}
		baseRefs[r] = ref
		baseEntries = append(baseEntries, entry{uint32(r), ref})
	}

	// Collapse locales that select the same packed table (e.g. zh and
	// zh-Hant-u-co-pinyin) so their deltas are written once.
	tableByPair := map[string]uint32{}
	localeTable := make([]uint32, len(names))
	tableRep := []int{}
	for li := range names {
		key := fmt.Sprintf("%d:%d", locales[li].lookupOffset, locales[li].valuesOffset)
		tid, ok := tableByPair[key]
		if !ok {
			tid = uint32(len(tableRep))
			tableByPair[key] = tid
			tableRep = append(tableRep, li)
		}
		localeTable[li] = tid
	}
	if localeTable[0] != 0 {
		panic("root table is not index 0")
	}

	deltaCodes := []uint32{}
	deltaRefs := []uint32{}
	deltaStart := make([]uint32, len(tableRep))
	deltaCount := make([]uint32, len(tableRep))
	for tid, li := range tableRep {
		deltaStart[tid] = uint32(len(deltaCodes))
		if tid == 0 {
			continue
		}
		for r := rune(0); r <= 0x10FFFF; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue
			}
			raw := lookupRaw(li, r)
			baseRef, inBase := baseRefs[r]
			if raw == 0 {
				if inBase {
					panic(fmt.Sprintf("locale %s removes base rune U+%04X", names[li], r))
				}
				continue
			}
			var ref uint32
			if ctype(raw) == 1 {
				ref = packContraction(raw)
			} else {
				ref = p.pack(resolveRune(li, raw, r))
			}
			if !inBase || ref != baseRef {
				deltaCodes = append(deltaCodes, uint32(r))
				deltaRefs = append(deltaRefs, ref)
			}
		}
		deltaCount[tid] = uint32(len(deltaCodes)) - deltaStart[tid]
	}

	// Combining classes for contraction lookahead (colltab.Table.matchContractionString).
	cccCodes := []uint32{}
	cccValues := []uint32{}
	for r := rune(0); r <= 0x10FFFF; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		prop := norm.NFD.PropertiesString(string(r))
		lead, trail := prop.LeadCCC(), prop.TrailCCC()
		if lead != 0 || trail != 0 {
			cccCodes = append(cccCodes, uint32(r))
			cccValues = append(cccValues, uint32(lead)|uint32(trail)<<8)
		}
	}

	ideoCodes := []uint32{}
	ideoValues := []uint32{}
	for r := rune(0); r <= 0x10FFFF; r++ {
		if !unicode.Is(unicode.Ideographic, r) {
			continue
		}
		if n := len(ideoCodes); n > 0 && uint32(r) == ideoValues[n-1]+1 {
			ideoValues[n-1] = uint32(r)
		} else {
			ideoCodes = append(ideoCodes, uint32(r))
			ideoValues = append(ideoValues, uint32(r))
		}
	}

	metas := make([]localeMeta, len(names))
	supported := map[string]bool{}
	for i, name := range names {
		metas[i] = parseLocaleMeta(name)
		if metas[i].lang != "und" {
			supported[metas[i].lang] = true
		}
	}
	supportedList := make([]string, 0, len(supported))
	for lang := range supported {
		supportedList = append(supportedList, lang)
	}
	sort.Strings(supportedList)
	aliasFrom := []string{}
	aliasTo := []string{}
	for length := 2; length <= 3; length++ {
		total := 1
		for i := 0; i < length; i++ {
			total *= 26
		}
		for value := 0; value < total; value++ {
			code := make([]byte, length)
			n := value
			for pos := length - 1; pos >= 0; pos-- {
				code[pos] = byte('a' + n%26)
				n /= 26
			}
			raw := string(code)
			parsed, err := language.Parse(raw)
			if err != nil {
				continue
			}
			canon, _ := language.All.Canonicalize(parsed)
			base, conf := canon.Base()
			if conf < language.High || !supported[base.String()] {
				continue
			}
			if raw != base.String() {
				aliasFrom = append(aliasFrom, raw)
				aliasTo = append(aliasTo, base.String())
			}
		}
	}

	var sb strings.Builder
	sb.WriteString("// Code generated by go/parityblood/codecs/gen; DO NOT EDIT.\n")
	sb.WriteString("// Source: golang.org/x/text/collate (CLDR 23, Unicode 6.2.0) packed tables.\n")
	sb.WriteString("namespace cave.runtime\n\n")

	// ASCII primary weights used by the ASCII fast path in locale.blood.
	asciiOrder := " _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$0123456789abcdefghijklmnopqrstuvwxyz"
	asciiWeights := make([]int64, 128)
	for i := range asciiWeights {
		asciiWeights[i] = -1
	}
	for i := 0; i < len(asciiOrder); i++ {
		ch := asciiOrder[i]
		asciiWeights[ch] = int64(i)
		if ch >= 'a' && ch <= 'z' {
			asciiWeights[ch-'a'+'A'] = int64(i)
		}
	}
	writeArray(&sb, "ASCII_PRIMARY", "i64", asciiWeights)
	writeArray(&sb, "IDEO_CODES", "u32", ideoCodes)
	writeArray(&sb, "IDEO_VALUES", "u32", ideoValues)

	sb.WriteString(fmt.Sprintf("pub const LOCALE_COUNT: u64 = %d\n\n", len(names)))
	sb.WriteString(fmt.Sprintf("pub const TABLE_COUNT: u64 = %d\n\n", len(tableRep)))
	sb.WriteString(fmt.Sprintf("pub const LOCALE_TAGS: [str; %d] = [\n", len(names)))
	for i, name := range names {
		if i%8 == 0 {
			sb.WriteString("    ")
		}
		fmt.Fprintf(&sb, "%q, ", name)
		if i%8 == 7 || i == len(names)-1 {
			sb.WriteString("\n")
		}
	}
	sb.WriteString("]\n\n")

	writeStringArray(&sb, "LOCALE_LANG", makeStrings(metas, func(m localeMeta) string { return m.lang }))
	writeStringArray(&sb, "LOCALE_SCRIPT", makeStrings(metas, func(m localeMeta) string { return m.script }))
	writeStringArray(&sb, "LOCALE_REGION", makeStrings(metas, func(m localeMeta) string { return m.region }))
	writeStringArray(&sb, "LOCALE_CO", makeStrings(metas, func(m localeMeta) string { return m.co }))
	writeStringArray(&sb, "LOCALE_VA", makeStrings(metas, func(m localeMeta) string { return m.va }))
	writeStringArray(&sb, "SUPPORTED_LANGS", supportedList)
	writeStringArray(&sb, "LANG_ALIAS_FROM", aliasFrom)
	writeStringArray(&sb, "LANG_ALIAS_TO", aliasTo)
	writeArray(&sb, "LOCALE_TABLE", "u32", localeTable)
	writeArray(&sb, "DELTA_START", "u32", deltaStart)
	writeArray(&sb, "DELTA_COUNT", "u32", deltaCount)

	elemPacked := make([]uint64, len(p.elems))
	for i, c := range p.elems {
		elemPacked[i] = packCE(c)
	}
	writeArray(&sb, "ELEM_POOL", "u64", elemPacked)

	baseCodes := make([]uint32, len(baseEntries))
	baseRefValues := make([]uint32, len(baseEntries))
	for i, e := range baseEntries {
		baseCodes[i] = e.code
		baseRefValues[i] = e.ref
	}
	writeArray(&sb, "BASE_CODES", "u32", baseCodes)
	writeArray(&sb, "BASE_REFS", "u32", baseRefValues)
	writeArray(&sb, "DELTA_CODES", "u32", deltaCodes)
	writeArray(&sb, "DELTA_REFS", "u32", deltaRefs)
	writeArray(&sb, "CONTRACT_REFS", "u32", contractRefs)

	ctPacked := make([]uint32, len(mainCTEntries))
	for i, e := range mainCTEntries {
		ctPacked[i] = uint32(e.L) | uint32(e.H)<<8 | uint32(e.N)<<16 | uint32(e.I)<<24
	}
	writeArray(&sb, "CT_ENTRIES", "u32", ctPacked)
	writeArray(&sb, "CCC_CODES", "u32", cccCodes)
	writeArray(&sb, "CCC_VALUES", "u32", cccValues)

	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(*outPath, []byte(sb.String()), 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %s: locales=%d tables=%d base=%d delta=%d poolElems=%d contracts=%d ccc=%d ideo=%d bytes=%d\n",
		*outPath, len(names), len(tableRep), len(baseEntries), len(deltaCodes), len(p.elems), len(contractRefs), len(cccCodes), len(ideoCodes), len(sb.String()))
}
