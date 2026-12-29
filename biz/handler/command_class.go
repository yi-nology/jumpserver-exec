package handler

// The risk of a batch of commands: the worst command in the list decides.

import (
	"github.com/yi-nology/jumpserver-kit/model/jms"
	"github.com/yi-nology/jumpserver-kit/pkg/risk"
)

// commandClassSeverity orders the command classes from the least to the
// most severe for a batch's summary.
//
// The order is written out rather than taken from the enum's numeric value:
// UNKNOWN sits between MODIFY and DANGEROUS. A command the classifier cannot
// place must not be reported as READ (kit: a command the parser cannot place
// is not proven safe), yet it must never outrank DANGEROUS — that is the
// class the confirmation gate acts on, and a batch holding one destructive
// command has to stay behind that gate.
func commandClassSeverity(c jms.CommandClass) int {
	switch c {
	case jms.CommandClass_DANGEROUS:
		return 3
	case jms.CommandClass_UNKNOWN:
		return 2
	case jms.CommandClass_MODIFY:
		return 1
	default:
		return 0
	}
}

// worstCommandClass is the risk of a batch of commands: the worst one in the
// list decides — one destructive command, or one command that changes the
// machine, is enough to name the batch.
//
// It answers the same question risk.Classify answers for jmsx_exec's single
// command, so the batch tools and the single-command tool cannot disagree
// about the same command.
func worstCommandClass(commands []string) jms.CommandClass {
	worst := jms.CommandClass_READ
	for _, c := range commands {
		if cc := risk.Classify(c); commandClassSeverity(cc) > commandClassSeverity(worst) {
			worst = cc
		}
	}
	return worst
}
