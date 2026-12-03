package content

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/content/xmlpatch"
)

const (
	areaFlagsFile        = "areaflags.map"
	areaFlagsHeaderBytes = 24
	maxAreaFlagsDim      = 16384
)

// orderedLimitDefs preserva a ordem exata de declaracao de <usageflags> e <valueflags>
// em cfglimitsdefinition.xml (indice 0..N-1 corresponde ao bit 1<<i em areaflags.map).
type orderedLimitDefs struct {
	usages []string
	values []string
}

func (fs *fileSet) loadOrderedLimits() (orderedLimitDefs, bool, bool) {
	d := fs.doc(limitsFile)
	if d == nil || d.Root == nil {
		return orderedLimitDefs{}, false, fs.bad[fs.key(limitsFile)]
	}
	collect := func(parent *xmlpatch.Node, child string) []string {
		if parent == nil {
			return nil
		}
		var out []string
		for _, n := range parent.ChildrenNamed(child) {
			if v, ok := n.Attr("name"); ok {
				if lv := lower(strings.TrimSpace(v)); lv != "" {
					out = append(out, lv)
				}
			}
		}
		return out
	}
	return orderedLimitDefs{
		usages: collect(d.Root.Child("usageflags"), "usage"),
		values: collect(d.Root.Child("valueflags"), "value"),
	}, true, false
}

// areaFlagsReader decodifica celulas de areaflags.map sob demanda via io.ReaderAt,
// sem carregar os 75-84 MiB do arquivo inteiro em RAM (Spike S-9 / orcamento < 40 MB).
type areaFlagsReader struct {
	r              io.ReaderAt
	layerW         uint32
	layerH         uint32
	worldW         uint32
	worldH         uint32
	usageBits      uint32
	valueBits      uint32
	usageOffset    int64
	valueOffset    int64
	usageValidMask uint32
	valueValidMask uint32
	usageBitByName map[string]uint32
	valueBitByName map[string]uint32
}

func validAreaFlagsBits(bits uint32) bool {
	switch bits {
	case 1, 2, 4, 8, 16, 32:
		return true
	default:
		return false
	}
}

func readExactAt(r io.ReaderAt, p []byte, off int64) error {
	n, err := r.ReadAt(p, off)
	if n == len(p) && (err == nil || errors.Is(err, io.EOF)) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func buildFlagBitMap(names []string, bits uint32) (map[string]uint32, uint32) {
	limit := len(names)
	if int(bits) < limit {
		limit = int(bits)
	}
	if limit > 32 {
		limit = 32
	}
	m := make(map[string]uint32, limit)
	var valid uint32
	for i := 0; i < limit; i++ {
		bit := uint32(1) << uint(i)
		valid |= bit
		if k := lower(strings.TrimSpace(names[i])); k != "" {
			m[k] |= bit
		}
	}
	return m, valid
}

// newAreaFlagsReader valida o cabecalho binario (little-endian) e as duas camadas
// (usage + value) de areaflags.map usando apenas leituras pontuais via io.ReaderAt.
func newAreaFlagsReader(r io.ReaderAt, size int64, lim orderedLimitDefs) (*areaFlagsReader, error) {
	if r == nil {
		return nil, errors.New("leitor nulo")
	}
	if size < areaFlagsHeaderBytes {
		return nil, fmt.Errorf("tamanho insuficiente (%d bytes; minimo %d)", size, areaFlagsHeaderBytes)
	}

	var hdr [20]byte
	if err := readExactAt(r, hdr[:], 0); err != nil {
		return nil, fmt.Errorf("falha ao ler cabecalho: %w", err)
	}

	layerW := binary.LittleEndian.Uint32(hdr[0:4])
	layerH := binary.LittleEndian.Uint32(hdr[4:8])
	worldW := binary.LittleEndian.Uint32(hdr[8:12])
	worldH := binary.LittleEndian.Uint32(hdr[12:16])
	usageBits := binary.LittleEndian.Uint32(hdr[16:20])

	if layerW == 0 || layerH == 0 || layerW > maxAreaFlagsDim || layerH > maxAreaFlagsDim {
		return nil, fmt.Errorf("dimensoes de grade invalidas (%dx%d)", layerW, layerH)
	}
	if worldW == 0 || worldH == 0 {
		return nil, fmt.Errorf("dimensoes de mundo invalidas (%dx%d)", worldW, worldH)
	}
	if !validAreaFlagsBits(usageBits) {
		return nil, fmt.Errorf("usage_bits invalido (%d)", usageBits)
	}

	cells := int64(layerW) * int64(layerH)
	usageTotalBits := cells * int64(usageBits)
	if usageTotalBits%8 != 0 {
		return nil, fmt.Errorf("camada usage desalinhada em bytes (%d bits)", usageTotalBits)
	}
	usageBytes := usageTotalBits / 8
	valHdrOff := int64(20) + usageBytes
	if valHdrOff+4 > size {
		return nil, fmt.Errorf("arquivo truncado antes do cabecalho value (offset %d, tamanho %d)", valHdrOff, size)
	}

	var vhdr [4]byte
	if err := readExactAt(r, vhdr[:], valHdrOff); err != nil {
		return nil, fmt.Errorf("falha ao ler cabecalho value: %w", err)
	}
	valueBits := binary.LittleEndian.Uint32(vhdr[:])
	if !validAreaFlagsBits(valueBits) {
		return nil, fmt.Errorf("value_bits invalido (%d)", valueBits)
	}

	valueTotalBits := cells * int64(valueBits)
	if valueTotalBits%8 != 0 {
		return nil, fmt.Errorf("camada value desalinhada em bytes (%d bits)", valueTotalBits)
	}
	valueBytes := valueTotalBits / 8
	expectedSize := int64(areaFlagsHeaderBytes) + usageBytes + valueBytes
	if size != expectedSize {
		return nil, fmt.Errorf("tamanho incompativel: obtido %d bytes, esperado %d", size, expectedSize)
	}

	usageMap, usageValid := buildFlagBitMap(lim.usages, usageBits)
	valueMap, valueValid := buildFlagBitMap(lim.values, valueBits)

	return &areaFlagsReader{
		r:              r,
		layerW:         layerW,
		layerH:         layerH,
		worldW:         worldW,
		worldH:         worldH,
		usageBits:      usageBits,
		valueBits:      valueBits,
		usageOffset:    20,
		valueOffset:    valHdrOff + 4,
		usageValidMask: usageValid,
		valueValidMask: valueValid,
		usageBitByName: usageMap,
		valueBitByName: valueMap,
	}, nil
}

func scaleAndClampCoord(v float64, layerDim, worldDim uint32) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	scaled := v * float64(layerDim) / float64(worldDim)
	if scaled <= 0 {
		return 0
	}
	if scaled >= float64(layerDim) {
		return int64(layerDim) - 1
	}
	return int64(scaled)
}

func (a *areaFlagsReader) readCell(layerOffset int64, bits uint32, idx int64) (uint32, error) {
	switch bits {
	case 32:
		var buf [4]byte
		if err := readExactAt(a.r, buf[:], layerOffset+idx*4); err != nil {
			return 0, err
		}
		return binary.LittleEndian.Uint32(buf[:]), nil
	case 16:
		var buf [2]byte
		if err := readExactAt(a.r, buf[:], layerOffset+idx*2); err != nil {
			return 0, err
		}
		return uint32(binary.LittleEndian.Uint16(buf[:])), nil
	case 8:
		var buf [1]byte
		if err := readExactAt(a.r, buf[:], layerOffset+idx); err != nil {
			return 0, err
		}
		return uint32(buf[0]), nil
	default:
		// Empacotamento sub-byte (1, 2 ou 4 bits) confirmado em LSB-first (Spike S-9).
		bitPos := idx * int64(bits)
		byteOff := layerOffset + (bitPos >> 3)
		shift := uint(bitPos & 7)
		mask := (uint32(1) << bits) - 1
		var buf [1]byte
		if err := readExactAt(a.r, buf[:], byteOff); err != nil {
			return 0, err
		}
		return (uint32(buf[0]) >> shift) & mask, nil
	}
}

// Lookup consulta os bitmasks (usage, value) da celula correspondente a coordenada (x, z) do DayZ,
// descartando com seguranca bits acima do tamanho das listas declaradas em cfglimitsdefinition.xml.
func (a *areaFlagsReader) Lookup(x, z float64) (uint32, uint32, error) {
	col := scaleAndClampCoord(x, a.layerW, a.worldW)
	row := scaleAndClampCoord(z, a.layerH, a.worldH)
	idx := row*int64(a.layerW) + col

	uMask, err := a.readCell(a.usageOffset, a.usageBits, idx)
	if err != nil {
		return 0, 0, err
	}
	vMask, err := a.readCell(a.valueOffset, a.valueBits, idx)
	if err != nil {
		return 0, 0, err
	}
	return uMask & a.usageValidMask, vMask & a.valueValidMask, nil
}

// UsageMaskFor converte um conjunto de nomes normalizados (minusculos) de <usage> em bitmask.
func (a *areaFlagsReader) UsageMaskFor(names map[string]bool) uint32 {
	if a == nil || len(names) == 0 {
		return 0
	}
	var mask uint32
	for name := range names {
		mask |= a.usageBitByName[name]
	}
	return mask
}

// ValueMaskFor converte um conjunto de nomes normalizados (minusculos) de <value> em bitmask.
func (a *areaFlagsReader) ValueMaskFor(names map[string]bool) uint32 {
	if a == nil || len(names) == 0 {
		return 0
	}
	var mask uint32
	for name := range names {
		mask |= a.valueBitByName[name]
	}
	return mask
}
