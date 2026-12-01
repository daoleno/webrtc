// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build !js

package webrtc

import (
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The application moves both agents to another working pair at once: the
// controlling side renominates it, the controlled side follows the nomination.
func TestICETransportRenominateCandidatePair(t *testing.T) {
	router, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "1.2.3.0/24", LoggerFactory: logging.NewDefaultLoggerFactory()})
	require.NoError(t, err)
	offerNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.3.4", "1.2.3.14"}})
	require.NoError(t, err)
	require.NoError(t, router.AddNet(offerNet))
	answerNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"1.2.3.5"}})
	require.NoError(t, err)
	require.NoError(t, router.AddNet(answerNet))
	require.NoError(t, router.Start())

	settings := func(n *vnet.Net) SettingEngine {
		se := SettingEngine{}
		se.SetNet(n)
		se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		se.SetNetworkTypes([]NetworkType{NetworkTypeUDP4})
		assert.NoError(t, se.SetICERenomination(WithManualRenomination()))

		return se
	}
	offerSE, answerSE := settings(offerNet), settings(answerNet)
	assert.False(t, offerSE.renomination.automatic, "manual renomination is not automatic")

	offerPC, err := NewAPI(WithSettingEngine(offerSE)).NewPeerConnection(Configuration{})
	require.NoError(t, err)
	answerPC, err := NewAPI(WithSettingEngine(answerSE)).NewPeerConnection(Configuration{})
	require.NoError(t, err)
	defer func() {
		closePairNow(t, offerPC, answerPC)
		assert.NoError(t, router.Stop())
	}()

	assert.ErrorIs(t, offerPC.iceTransport.RenominateCandidatePair(nil), errICECandidatePairNil)

	connectAndWaitForICE(t, offerPC, answerPC)
	offerAgent, answerAgent := getAgent(t, offerPC), getAgent(t, answerPC)

	// Another pair than the selected one, once it has answered a check.
	var targetLocal, targetRemote ice.Candidate
	assert.Eventually(t, func() bool {
		targetLocal, targetRemote = otherSucceededPair(offerAgent, selectedCandidatePair(t, offerPC))

		return targetLocal != nil
	}, 10*time.Second, 50*time.Millisecond, "no second working pair")
	require.NotNil(t, targetLocal)

	local, err := newICECandidateFromICE(targetLocal, "", 0)
	require.NoError(t, err)
	remote, err := newICECandidateFromICE(targetRemote, "", 0)
	require.NoError(t, err)
	assert.Error(t, answerPC.iceTransport.RenominateCandidatePair(NewICECandidatePair(&remote, &local)),
		"the controlled side cannot renominate")
	require.NoError(t, offerPC.iceTransport.RenominateCandidatePair(NewICECandidatePair(&local, &remote)))

	assert.Eventually(t, func() bool {
		pair, err := answerAgent.GetSelectedCandidatePair()

		return err == nil && pair != nil && pair.Remote.Address() == targetLocal.Address() &&
			pair.Remote.Port() == targetLocal.Port()
	}, 3*time.Second, 20*time.Millisecond, "the controlled side did not move to the renominated pair")

	unknown := ICECandidate{Address: "9.9.9.9", Port: 9, Protocol: ICEProtocolUDP, Typ: ICECandidateTypeHost}
	assert.ErrorIs(t, offerPC.iceTransport.RenominateCandidatePair(NewICECandidatePair(&unknown, &remote)),
		ice.ErrCandidatePairNotFound)
}

// otherSucceededPair is a succeeded pair of agent's whose local candidate is
// not the selected pair's (nil until there is one).
func otherSucceededPair(agent *ice.Agent, selected *ice.CandidatePair) (ice.Candidate, ice.Candidate) {
	if selected == nil {
		return nil, nil
	}
	locals, _ := agent.GetLocalCandidates()
	remotes, _ := agent.GetRemoteCandidates()
	byID := map[string]ice.Candidate{}
	for _, c := range append(locals, remotes...) {
		byID[c.ID()] = c
	}
	for _, stats := range agent.GetCandidatePairsStats() {
		if stats.State != ice.CandidatePairStateSucceeded || stats.LocalCandidateID == selected.Local.ID() {
			continue
		}
		local, remote := byID[stats.LocalCandidateID], byID[stats.RemoteCandidateID]
		if local != nil && remote != nil {
			return local, remote
		}
	}

	return nil, nil
}
