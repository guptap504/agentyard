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
	MOVQ	0(SP), R12
	LEAQ	8(SP), R13
	MOVQ	$1, R14
	MOVQ	$0x003d657079742d2d, BX // "--type="
	MOVQ	$0x00ffffffffffffff, CX
next:
	CMPQ	R14, R12
	JGE	own
	MOVQ	(R13)(R14*8), AX
	INCQ	R14
	MOVQ	(AX), AX // the environment comes after the arguments, so there are 8 bytes
	ANDQ	CX, AX
	CMPQ	AX, BX
	JNE	next

	// main(argc, argv) of a program in C; the stack is even to 16 bytes
	SUBQ	$32, SP
	LEAQ	library<>(SB), DI
	CALL	agentyard_getenv(SB)
	MOVQ	AX, DI
	MOVL	$2, SI // RTLD_NOW
	CALL	agentyard_dlopen(SB)
	TESTQ	AX, AX
	JZ	fail
	MOVQ	AX, BX
	MOVQ	AX, DI
	LEAQ	hash<>(SB), SI
	CALL	agentyard_dlsym(SB)
	TESTQ	AX, AX
	JZ	fail
	MOVL	$const_api, DI
	XORL	SI, SI
	CALL	AX
	MOVQ	BX, DI
	LEAQ	execute<>(SB), SI
	CALL	agentyard_dlsym(SB)
	TESTQ	AX, AX
	JZ	fail
	MOVQ	R12, 8(SP) // cef_main_args_t
	MOVQ	R13, 16(SP)
	LEAQ	8(SP), DI
	XORL	SI, SI
	XORL	DX, DX
	CALL	AX
	MOVL	AX, DI
	CALL	agentyard_exit(SB)
fail:
	CALL	agentyard_dlerror(SB)
	MOVQ	AX, DX
	LEAQ	failed<>(SB), SI
	MOVL	$2, DI
	XORL	AX, AX // no floating point among what follows
	CALL	agentyard_dprintf(SB)
	MOVL	$1, DI
	CALL	agentyard_exit(SB)

own:
	JMP	_rt0_amd64_linux(SB)
