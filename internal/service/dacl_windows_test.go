//go:build windows

package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestMergeSelfRestartDACLIdempotentAndPreservesAdminsSystem(t *testing.T) {
	// Simula DACL padrao de um servico com SYSTEM (SY) e Administrators (BA).
	origSD, err := windows.SecurityDescriptorFromString("D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)")
	require.NoError(t, err)
	origDACL, _, err := origSD.DACL()
	require.NoError(t, err)

	// Usa um SID de servico sintetico valido (NT SERVICE\ToxicLoopZDaemon ou SID conhecido para teste sem SCM).
	trusteeSID, err := windows.StringToSid("S-1-5-80-123456789-987654321-111111111-222222222-333333333")
	require.NoError(t, err)

	merged1, err := mergeSelfRestartDACL(origDACL, trusteeSID)
	require.NoError(t, err)

	sd1, err := windows.NewSecurityDescriptor()
	require.NoError(t, err)
	require.NoError(t, sd1.SetDACL(merged1, true, false))
	sddl1 := sd1.String()

	// SYSTEM e Administrators preservados intactos.
	assert.Contains(t, sddl1, ";;;SY)")
	assert.Contains(t, sddl1, ";;;BA)")
	// Trustee recebeu apenas RP (SERVICE_START) + WP (SERVICE_STOP) + LC (SERVICE_QUERY_STATUS) = 0x34 (LCRPWP).
	assert.Contains(t, sddl1, ";;;S-1-5-80-123456789-987654321-111111111-222222222-333333333)")
	assert.Equal(t, 1, strings.Count(sddl1, "S-1-5-80-123456789-987654321-111111111-222222222-333333333"))

	// Aplicar novamente deve ser idempotente (nao duplica ACEs).
	merged2, err := mergeSelfRestartDACL(merged1, trusteeSID)
	require.NoError(t, err)

	sd2, err := windows.NewSecurityDescriptor()
	require.NoError(t, err)
	require.NoError(t, sd2.SetDACL(merged2, true, false))
	assert.Equal(t, sddl1, sd2.String())
}
