//go:build !cgo

#include "go_asm.h"
#include "textflag.h"

// The strings that C's functions get; what is not said of them is zero.
DATA library<>+0(SB)/8, $"AGENTYAR"
DATA library<>+8(SB)/8, $"D_LIBCEF"
GLOBL library<>(SB), RODATA|NOPTR, $17

DATA hash<>+0(SB)/8, $"cef_api_"
DATA hash<>+8(SB)/4, $"hash"
GLOBL hash<>(SB), RODATA|NOPTR, $13

DATA execute<>+0(SB)/8, $"cef_exec"
DATA execute<>+8(SB)/8, $"ute_proc"
DATA execute<>+16(SB)/3, $"ess"
GLOBL execute<>(SB), RODATA|NOPTR, $20

DATA failed<>+0(SB)/8, $"agentyar"
DATA failed<>+8(SB)/8, $"d-browse"
DATA failed<>+16(SB)/8, $"r helper"
DATA failed<>+24(SB)/5, $": %s\n"
GLOBL failed<>(SB), RODATA|NOPTR, $30

// The system's loader has loaded C's library and jumps here, with the number of
// arguments and then their addresses on the stack.
TEXT ·start(SB), NOSPLIT|NOFRAME, $0
	MOVD	0(RSP), R19
	ADD	$8, RSP, R20
	MOVD	$1, R21
next:
	CMP	R19, R21
	BGE	own
	MOVD	(R20)(R21<<3), R2
	ADD	$1, R21
	MOVD	(R2), R3 // the environment comes after the arguments, so there are 8 bytes
	AND	$0x00ffffffffffffff, R3
	MOVD	$0x003d657079742d2d, R4 // "--type="
	CMP	R3, R4
	BNE	next

	// main(argc, argv) of a program in C
	SUB	$32, RSP
	MOVD	$library<>(SB), R0
	BL	agentyard_getenv(SB)
	MOVD	$2, R1 // RTLD_NOW
	BL	agentyard_dlopen(SB)
	CBZ	R0, fail
	MOVD	R0, R22
	MOVD	$hash<>(SB), R1
	BL	agentyard_dlsym(SB)
	CBZ	R0, fail
	MOVD	R0, R9
	MOVD	$const_api, R0
	MOVD	$0, R1
	BL	(R9)
	MOVD	R22, R0
	MOVD	$execute<>(SB), R1
	BL	agentyard_dlsym(SB)
	CBZ	R0, fail
	MOVD	R0, R9
	MOVD	R19, 8(RSP) // cef_main_args_t
	MOVD	R20, 16(RSP)
	ADD	$8, RSP, R0
	MOVD	$0, R1
	MOVD	$0, R2
	BL	(R9)
	BL	agentyard_exit(SB)
fail:
	BL	agentyard_dlerror(SB)
	MOVD	R0, R2
	MOVD	$failed<>(SB), R1
	MOVD	$2, R0
	BL	agentyard_dprintf(SB)
	MOVD	$1, R0
	BL	agentyard_exit(SB)

own:
	JMP	_rt0_arm64_linux(SB)
