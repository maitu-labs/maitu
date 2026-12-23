package csindex

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// v4 P4：中证官网成分文件是老式 Excel（.xls，OLE 复合文档 + BIFF8）。
// 仓库不引第三方 Excel 依赖，这里只实现读取“第一个工作表的单元格文本”所需的最小子集：
// 复合文档的 FAT / MiniFAT 链、Workbook 流、共享字符串表（SST，含 CONTINUE 跨段）、
// LABELSST / LABEL / NUMBER / RK / MULRK 单元格。公式、格式、合并单元格等一律忽略。
// 输入是不可信的外部文件：所有偏移与长度都做边界检查，链长度有上限，不会死循环。

var errNotXLS = errors.New("xls: 不是 OLE 复合文档")

const (
	cfbFreeSect   = 0xFFFFFFFF
	cfbEndOfChain = 0xFFFFFFFE
	cfbMaxChain   = 1 << 20 // 链长度上限（512B 扇区约 512MB），防止环形链死循环
)

type cfb struct {
	data     []byte
	secSize  int
	miniSize int
	fat      []uint32
	miniFAT  []uint32
	miniData []byte
	miniCut  uint32
	dirChain []byte
}

func le16(b []byte, off int) uint16 { return binary.LittleEndian.Uint16(b[off:]) }
func le32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

func (c *cfb) sector(id uint32) ([]byte, error) {
	off := (int(id) + 1) * c.secSize
	if id >= cfbEndOfChain-1 || off < 0 || off+c.secSize > len(c.data) {
		return nil, fmt.Errorf("xls: 扇区 %d 越界", id)
	}
	return c.data[off : off+c.secSize], nil
}

func (c *cfb) chain(start uint32, fat []uint32, read func(uint32) ([]byte, error)) ([]byte, error) {
	var out []byte
	for id, n := start, 0; id != cfbEndOfChain; n++ {
		if n > cfbMaxChain || n > len(c.data)/c.miniSize || int(id) >= len(fat) {
			return nil, fmt.Errorf("xls: 扇区链异常（%d）", id)
		}
		b, err := read(id)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
		id = fat[id]
	}
	return out, nil
}

func parseCFB(data []byte) (*cfb, error) {
	if len(data) < 512 || binary.LittleEndian.Uint64(data) != 0xE11AB1A1E011CFD0 {
		return nil, errNotXLS
	}
	shift := le16(data, 0x1E)
	miniShift := le16(data, 0x20)
	if shift < 7 || shift > 16 || miniShift > shift {
		return nil, fmt.Errorf("xls: 扇区大小异常")
	}
	c := &cfb{data: data, secSize: 1 << shift, miniSize: 1 << miniShift, miniCut: le32(data, 0x38)}
	// DIFAT：头部 109 项 + DIFAT 扇区链。
	var difat []uint32
	for i := 0; i < 109; i++ {
		difat = append(difat, le32(data, 0x4C+i*4))
	}
	next, numDifat := le32(data, 0x44), int(le32(data, 0x48))
	numDifat = min(numDifat, len(data)/c.secSize) // 扇区数来自文件，按文件实际大小封顶
	for i := 0; i < numDifat && next != cfbEndOfChain && next != cfbFreeSect; i++ {
		s, err := c.sector(next)
		if err != nil {
			return nil, err
		}
		per := c.secSize/4 - 1
		for j := 0; j < per; j++ {
			difat = append(difat, le32(s, j*4))
		}
		next = le32(s, per*4)
	}
	numFAT := int(le32(data, 0x2C))
	for _, id := range difat {
		if len(c.fat)/(c.secSize/4) >= numFAT || id == cfbFreeSect || id == cfbEndOfChain {
			continue
		}
		s, err := c.sector(id)
		if err != nil {
			return nil, err
		}
		for j := 0; j < c.secSize/4; j++ {
			c.fat = append(c.fat, le32(s, j*4))
		}
	}
	dir, err := c.chain(le32(data, 0x30), c.fat, c.sector)
	if err != nil {
		return nil, err
	}
	c.dirChain = dir
	if mfStart, mfN := le32(data, 0x3C), le32(data, 0x40); mfN > 0 && mfStart != cfbEndOfChain {
		raw, err := c.chain(mfStart, c.fat, c.sector)
		if err != nil {
			return nil, err
		}
		for j := 0; j+4 <= len(raw); j += 4 {
			c.miniFAT = append(c.miniFAT, le32(raw, j))
		}
	}
	// 根目录项（第 0 项）的数据就是 mini 流的容器。
	if len(dir) >= 128 {
		if start := le32(dir, 0x74); start != cfbEndOfChain && start != cfbFreeSect {
			mini, err := c.chain(start, c.fat, c.sector)
			if err != nil {
				return nil, err
			}
			c.miniData = mini
		}
	}
	return c, nil
}

// stream 按名称（不区分大小写）读出一个流的完整内容。
func (c *cfb) stream(name string) ([]byte, error) {
	for off := 0; off+128 <= len(c.dirChain); off += 128 {
		e := c.dirChain[off : off+128]
		nlen := int(le16(e, 0x40))
		if e[0x42] != 2 || nlen < 2 || nlen > 64 {
			continue
		}
		u := make([]uint16, 0, nlen/2-1)
		for i := 0; i+1 < nlen-2; i += 2 {
			u = append(u, le16(e, i))
		}
		if !strings.EqualFold(string(utf16.Decode(u)), name) {
			continue
		}
		start, size := le32(e, 0x74), le32(e, 0x78)
		var raw []byte
		var err error
		if size < c.miniCut {
			raw, err = c.chain(start, c.miniFAT, func(id uint32) ([]byte, error) {
				o := int(id) * c.miniSize
				if o < 0 || o+c.miniSize > len(c.miniData) {
					return nil, fmt.Errorf("xls: mini 扇区 %d 越界", id)
				}
				return c.miniData[o : o+c.miniSize], nil
			})
		} else {
			raw, err = c.chain(start, c.fat, c.sector)
		}
		if err != nil {
			return nil, err
		}
		if int(size) > len(raw) {
			return nil, fmt.Errorf("xls: 流 %s 长度不足", name)
		}
		return raw[:size], nil
	}
	return nil, fmt.Errorf("xls: 找不到流 %s", name)
}

// biffReader 按记录读 BIFF8 流，SST 跨 CONTINUE 时按段读取字符。
type biffRec struct {
	typ  uint16
	data []byte
}

func biffRecords(wb []byte) []biffRec {
	var out []biffRec
	for off := 0; off+4 <= len(wb); {
		typ, n := le16(wb, off), int(le16(wb, off+2))
		if off+4+n > len(wb) {
			break
		}
		out = append(out, biffRec{typ: typ, data: wb[off+4 : off+4+n]})
		off += 4 + n
	}
	return out
}

// sstReader 把 SST 与其后的 CONTINUE 段串成一个读取器：字符数据跨段时，新段首字节是新的“是否双字节”标志。
type sstReader struct {
	segs [][]byte
	seg  int
	pos  int
}

func (r *sstReader) avail() int {
	if r.seg >= len(r.segs) {
		return 0
	}
	return len(r.segs[r.seg]) - r.pos
}

func (r *sstReader) next() bool {
	for r.avail() <= 0 {
		if r.seg >= len(r.segs) {
			return false
		}
		r.seg++
		r.pos = 0
		if r.seg >= len(r.segs) {
			return false
		}
	}
	return true
}

func (r *sstReader) bytes(n int) ([]byte, bool) {
	out := make([]byte, 0, n)
	for len(out) < n {
		if !r.next() {
			return nil, false
		}
		take := min(n-len(out), r.avail())
		out = append(out, r.segs[r.seg][r.pos:r.pos+take]...)
		r.pos += take
	}
	return out, true
}

// skip 跳过 n 字节（不分配内存；n 来自文件，按剩余数据封顶）。
func (r *sstReader) skip(n int) bool {
	for n > 0 {
		if !r.next() {
			return false
		}
		take := min(n, r.avail())
		r.pos += take
		n -= take
	}
	return true
}

// chars 读 cch 个字符；跨段时新段开头 1 字节标志决定后续字符宽度。
func (r *sstReader) chars(cch int, wide bool) (string, bool) {
	var u []uint16
	for len(u) < cch {
		if r.avail() <= 0 {
			if !r.next() {
				return "", false
			}
			wide = r.segs[r.seg][r.pos]&0x01 != 0
			r.pos++
			continue
		}
		if wide {
			if r.avail() < 2 {
				return "", false
			}
			u = append(u, le16(r.segs[r.seg], r.pos))
			r.pos += 2
		} else {
			u = append(u, uint16(r.segs[r.seg][r.pos]))
			r.pos++
		}
	}
	return string(utf16.Decode(u)), true
}

func (r *sstReader) str() (string, bool) {
	hdr, ok := r.bytes(3)
	if !ok {
		return "", false
	}
	cch, flags := int(le16(hdr, 0)), hdr[2]
	runs, ext := 0, 0
	if flags&0x08 != 0 {
		b, ok := r.bytes(2)
		if !ok {
			return "", false
		}
		runs = int(le16(b, 0))
	}
	if flags&0x04 != 0 {
		b, ok := r.bytes(4)
		if !ok {
			return "", false
		}
		ext = int(le32(b, 0))
	}
	s, ok := r.chars(cch, flags&0x01 != 0)
	if !ok {
		return "", false
	}
	if !r.skip(runs*4) || !r.skip(ext) {
		return s, true // 末尾附加数据缺失不影响已读出的文本
	}
	return s, true
}

func parseSST(recs []biffRec, i int) []string {
	segs := [][]byte{recs[i].data}
	for j := i + 1; j < len(recs) && recs[j].typ == 0x003C; j++ {
		segs = append(segs, recs[j].data)
	}
	if len(segs[0]) < 8 {
		return nil
	}
	unique := int(le32(segs[0], 4))
	r := &sstReader{segs: segs, pos: 8}
	out := make([]string, 0, min(unique, 1<<16))
	for k := 0; k < unique; k++ {
		s, ok := r.str()
		if !ok {
			break
		}
		out = append(out, s)
	}
	return out
}

// unicodeString 解析单元格里的 XLUnicodeString（cch uint16 + 标志 + 字符）。
func unicodeString(b []byte) string {
	if len(b) < 3 {
		return ""
	}
	cch, wide := int(le16(b, 0)), b[2]&0x01 != 0
	b = b[3:]
	if wide {
		if len(b) < cch*2 {
			cch = len(b) / 2
		}
		u := make([]uint16, cch)
		for i := range u {
			u[i] = le16(b, i*2)
		}
		return string(utf16.Decode(u))
	}
	if len(b) < cch {
		cch = len(b)
	}
	u := make([]uint16, cch)
	for i := range u {
		u[i] = uint16(b[i])
	}
	return string(utf16.Decode(u))
}

func rkValue(rk uint32) float64 {
	var v float64
	if rk&0x02 != 0 {
		v = float64(int32(rk) >> 2)
	} else {
		v = math.Float64frombits(uint64(rk&0xFFFFFFFC) << 32)
	}
	if rk&0x01 != 0 {
		v /= 100
	}
	return v
}

func numText(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// ReadXLSFirstSheet 读出 .xls 第一个工作表的文本网格（行 → 列 → 文本；数字转成不带多余小数的文本）。
func ReadXLSFirstSheet(data []byte) ([][]string, error) {
	c, err := parseCFB(data)
	if err != nil {
		return nil, err
	}
	wb, err := c.stream("Workbook")
	if err != nil {
		if wb, err = c.stream("Book"); err != nil {
			return nil, err
		}
	}
	recs := biffRecords(wb)
	var sst []string
	grid := map[int]map[int]string{}
	maxRow := -1
	set := func(row, col int, v string) {
		if grid[row] == nil {
			grid[row] = map[int]string{}
		}
		grid[row][col] = v
		maxRow = max(maxRow, row)
	}
	bofs := 0
	for i, rec := range recs {
		d := rec.data
		switch rec.typ {
		case 0x0809: // BOF：第 1 个是工作簿全局，第 2 个起是工作表
			bofs++
		case 0x000A: // EOF：第一个工作表读完就停
			if bofs >= 2 {
				goto done
			}
		case 0x00FC:
			sst = parseSST(recs, i)
		}
		if bofs < 2 {
			continue
		}
		switch rec.typ {
		case 0x00FD: // LABELSST
			if len(d) >= 10 {
				if idx := int(le32(d, 6)); idx < len(sst) {
					set(int(le16(d, 0)), int(le16(d, 2)), sst[idx])
				}
			}
		case 0x0204: // LABEL
			if len(d) >= 8 {
				set(int(le16(d, 0)), int(le16(d, 2)), unicodeString(d[6:]))
			}
		case 0x0203: // NUMBER
			if len(d) >= 14 {
				set(int(le16(d, 0)), int(le16(d, 2)), numText(math.Float64frombits(binary.LittleEndian.Uint64(d[6:]))))
			}
		case 0x027E: // RK
			if len(d) >= 10 {
				set(int(le16(d, 0)), int(le16(d, 2)), numText(rkValue(le32(d, 6))))
			}
		case 0x00BD: // MULRK：row、首列、(xf+rk)×n、末列
			if len(d) >= 6 {
				row, col := int(le16(d, 0)), int(le16(d, 2))
				for off := 4; off+6 <= len(d)-2; off += 6 {
					set(row, col, numText(rkValue(le32(d, off+2))))
					col++
				}
			}
		}
	}
done:
	if maxRow < 0 {
		return nil, errors.New("xls: 第一个工作表没有单元格")
	}
	out := make([][]string, maxRow+1)
	for r, cols := range grid {
		maxCol := -1
		for c := range cols {
			maxCol = max(maxCol, c)
		}
		row := make([]string, maxCol+1)
		for c, v := range cols {
			row[c] = strings.TrimSpace(v)
		}
		out[r] = row
	}
	return out, nil
}
