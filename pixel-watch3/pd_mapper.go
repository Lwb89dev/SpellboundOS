//go:build linux

package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Pure-Go Qualcomm Protection Domain Mapper (QMI SERVREG_LOC = service 66) responder.
//
// Reads Qualcomm *.jsn service-registry descriptors from /vendor/firmware and
// /vendor/firmware_mnt/image and serves QMI_SERVREG_LOC_GET_DOMAIN_LIST_REQ (0x0021)
// over AF_QIPCRTR so kernel drivers like q6_pdr_dlkm / gpr_dlkm / spf_core_platform
// can resolve msm/adsp/audio_pd and bring up LPASS ALSA soundcards cleanly.

const (
	qmiServregLocGetDomainListReq  = uint16(0x0021)
	qmiServregLocGetDomainListResp = uint16(0x0021)
	qmiServregLocPFRReq            = uint16(0x0022)
)

type pdJSONFile struct {
	Domain struct {
		Soc           string `json:"soc"`
		Domain        string `json:"domain"`
		Subdomain     string `json:"subdomain"`
		QMIInstanceID uint32 `json:"qmi_instance_id"`
	} `json:"sr_domain"`
	Services []struct {
		Provider         string `json:"provider"`
		Service          string `json:"service"`
		ServiceDataValid uint8  `json:"service_data_valid"`
		ServiceData      uint32 `json:"service_data"`
	} `json:"sr_service"`
}

type pdDomainEntry struct {
	DomainName       string
	InstanceID       uint32
	ServiceDataValid uint8
	ServiceData      uint32
}

type pdMapperDB struct {
	byService map[string][]pdDomainEntry
	files     []string
}

func loadPDMapperDB(dirs ...string) *pdMapperDB {
	db := &pdMapperDB{
		byService: make(map[string][]pdDomainEntry),
	}
	seenFile := make(map[string]bool)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jsn") {
				continue
			}
			full := filepath.Join(dir, e.Name())
			canon := full
			if resolved, rErr := filepath.EvalSymlinks(full); rErr == nil {
				canon = resolved
			}
			if seenFile[canon] {
				continue
			}
			seenFile[canon] = true
			raw, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			var doc pdJSONFile
			if err := json.Unmarshal(raw, &doc); err != nil {
				continue
			}
			if doc.Domain.Soc == "" || doc.Domain.Domain == "" {
				continue
			}
			domName := doc.Domain.Soc + "/" + doc.Domain.Domain
			if doc.Domain.Subdomain != "" {
				domName += "/" + doc.Domain.Subdomain
			}
			db.files = append(db.files, e.Name()+"->"+domName)
			for _, svc := range doc.Services {
				if svc.Provider == "" || svc.Service == "" {
					continue
				}
				key := svc.Provider + "/" + svc.Service
				db.byService[key] = append(db.byService[key], pdDomainEntry{
					DomainName:       domName,
					InstanceID:       doc.Domain.QMIInstanceID,
					ServiceDataValid: svc.ServiceDataValid,
					ServiceData:      svc.ServiceData,
				})
			}
		}
	}
	return db
}

func encodeServregDomainListResp(txnID uint16, domains []pdDomainEntry) []byte {
	// TLV 0x02: qmi_response_type_v01 (result=0, err=0)
	respTLV := make([]byte, 4)
	if len(domains) == 0 {
		// QMI_RESULT_FAILURE_V01 = 1, QMI_ERR_MISSING_ARG / QMI_ERR_INVALID_ID = 0x29
		binary.LittleEndian.PutUint16(respTLV[0:2], 1)
		binary.LittleEndian.PutUint16(respTLV[2:4], 0x29)
		return buildQMIMessage(0x02, txnID, qmiServregLocGetDomainListResp, []qmiTLV{
			{Type: 0x02, Value: respTLV},
		})
	}
	totBuf := make([]byte, 2)
	binary.LittleEndian.PutUint16(totBuf, uint16(len(domains)))
	revBuf := make([]byte, 2)
	binary.LittleEndian.PutUint16(revBuf, 1)

	// TLV 0x12: domain_list: uint8 count + entries:
	//   uint8 name_len + name bytes + uint32 instance_id + uint8 svc_data_valid + uint32 svc_data
	listBuf := []byte{byte(len(domains))}
	for _, d := range domains {
		name := d.DomainName
		if len(name) > 255 {
			name = name[:255]
		}
		listBuf = append(listBuf, byte(len(name)))
		listBuf = append(listBuf, []byte(name)...)
		var tail [9]byte
		binary.LittleEndian.PutUint32(tail[0:4], d.InstanceID)
		tail[4] = d.ServiceDataValid
		binary.LittleEndian.PutUint32(tail[5:9], d.ServiceData)
		listBuf = append(listBuf, tail[:]...)
	}

	return buildQMIMessage(0x02, txnID, qmiServregLocGetDomainListResp, []qmiTLV{
		{Type: 0x02, Value: respTLV},
		{Type: 0x10, Value: totBuf},
		{Type: 0x11, Value: revBuf},
		{Type: 0x12, Value: listBuf},
	})
}

func encodeQRTRCtrlNewServer(service, instance, node, port uint32) []byte {
	pkt := make([]byte, 20)
	binary.LittleEndian.PutUint32(pkt[0:4], qrtrTypeNewServer)
	binary.LittleEndian.PutUint32(pkt[4:8], service)
	binary.LittleEndian.PutUint32(pkt[8:12], instance)
	binary.LittleEndian.PutUint32(pkt[12:16], node)
	binary.LittleEndian.PutUint32(pkt[16:20], port)
	return pkt
}

var (
	pdMapperMu      sync.Mutex
	pdMapperStarted bool
	pdMapperInfo    string
)

func ensurePDMapperStarted(logs *RingLog) (string, error) {
	pdMapperMu.Lock()
	defer pdMapperMu.Unlock()
	if pdMapperStarted {
		return pdMapperInfo, nil
	}
	db := loadPDMapperDB("/vendor/firmware", "/vendor/firmware_mnt/image", "/lib/firmware")
	if len(db.byService) == 0 {
		return "pd-mapper: no .jsn descriptors found", nil
	}
	fd, local, err := qrtrOpenSocket()
	if err != nil {
		return "", err
	}
	// Bind explicitly so kernel assigns a stable QRTR port for our server.
	var bindSA sockaddrQRTR
	bindSA.Family = afQIPCRTR
	_, _, errno := syscall.Syscall(syscall.SYS_BIND, uintptr(fd), uintptr(unsafe.Pointer(&bindSA)), unsafe.Sizeof(bindSA))
	if errno != 0 && errno != syscall.EINVAL {
		_ = syscall.Close(fd)
		return "", fmt.Errorf("bind(AF_QIPCRTR): %w", errno)
	}
	saLen := uint32(unsafe.Sizeof(local))
	_, _, _ = syscall.Syscall(syscall.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(&local)), uintptr(unsafe.Pointer(&saLen)))

	ctrl := sockaddrQRTR{
		Family: afQIPCRTR,
		Node:   local.Node,
		Port:   qrtrPortCtrl,
	}
	// Register QMI_SERVREG_LOC (service=0x40=64, version=1, instance=1 -> QRTR inst=(1<<8)|1=257)
	// matching Linux kernel drivers/soc/qcom/pdr_interface.c:
	//   qmi_add_lookup(&pdr->locator_hdl, SERVREG_LOCATOR_SERVICE, 1, 1)
	const servregLocQRTRInstance = uint32((1 << 8) | 1)
	if err := qrtrSendTo(fd, ctrl, encodeQRTRCtrlNewServer(qmiSvcPDR, servregLocQRTRInstance, local.Node, local.Port)); err != nil {
		_ = syscall.Close(fd)
		return "", fmt.Errorf("pd-mapper register SERVREG_LOC: %w", err)
	}
	// Re-query assigned ephemeral port after first sendto.
	saLen = uint32(unsafe.Sizeof(local))
	_, _, _ = syscall.Syscall(syscall.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(&local)), uintptr(unsafe.Pointer(&saLen)))

	pdMapperStarted = true
	pdMapperInfo = fmt.Sprintf("pd-mapper LIVE (svc=%d inst=%d node=%d port=%d files=%v services=%d)",
		qmiSvcPDR, servregLocQRTRInstance, local.Node, local.Port, db.files, len(db.byService))

	go func() {
		defer syscall.Close(fd)
		buf := make([]byte, 4096)
		for {
			n, src, rErr := qrtrRecvFrom(fd, buf, 2*time.Second)
			if rErr != nil {
				if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
					continue
				}
				return
			}
			if src.Port == qrtrPortCtrl || n < 7 {
				continue
			}
			_, txnID, msgID, tlvs, pErr := parseQMIMessage(buf[:n])
			if pErr != nil {
				continue
			}
			switch msgID {
			case qmiServregLocGetDomainListReq:
				svcName := ""
				if raw, ok := tlvs[0x01]; ok {
					svcName = strings.TrimRight(string(raw), "\x00")
				}
				domains := db.byService[svcName]
				if logs != nil {
					logs.Log("info", "pd-mapper", "SERVREG_LOC query=%q -> %d domains", svcName, len(domains))
				}
				resp := encodeServregDomainListResp(txnID, domains)
				_ = qrtrSendTo(fd, src, resp)
			case qmiServregLocPFRReq:
				resp := buildQMIMessage(0x02, txnID, qmiServregLocPFRReq, []qmiTLV{
					{Type: 0x02, Value: make([]byte, 4)},
				})
				_ = qrtrSendTo(fd, src, resp)
			}
		}
	}()
	return pdMapperInfo, nil
}
