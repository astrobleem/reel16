/* First-party DOS CgaRuns adapted to ELKS ia16 regparmcall. GPL-3.0.
 * Input AX points to a fully validated WZR1 command stream, exactly 8000
 * cells. Hardware interrupts remain enabled. Poll after each 512 cells. */
#include "backend.h"
.code16
.text
#ifndef BUDDY_NANOX
.global render_cga_packet
.type render_cga_packet,@function
render_cga_packet:
 push %bp
 push %bx
 push %si
 push %di
 push %es
 mov %ax,%si
 mov $0xb800,%ax
 mov %ax,%es
 mov $BUDDY_CGA_START,%di
 mov $512,%bx
 cld
.Lcommand:
 cmp $BUDDY_CGA_END,%di
 jae .Ldone
 lodsw
 mov %ax,%dx
 and $0x7fff,%dx
 /* The validated command sign distinguishes fill from literal. */
 test %ax,%ax
 jns .Lliteral
 lodsb
 mov %al,%ah
 mov $0xde,%al
 /* Common short fill fits the remaining 512-cell input-service budget.
  * REP STOSW preserves the SUB flags, so its zero budget falls through
  * to the same control poll. Large fills retain the original split path. */
 cmp %bx,%dx
 ja .Lfill
 mov %dx,%cx
 sub %dx,%bx
 rep stosw
 jnz .Lcommand
 call .Lpoll
 jz .Labort
 jmp .Lcommand
.Lfill:
 mov %dx,%cx
 cmp %bx,%cx
 jbe .Lfillcount
 mov %bx,%cx
.Lfillcount:
 sub %cx,%dx
 sub %cx,%bx
 rep stosw
 or %bx,%bx
 jnz .Lfillmore
 call .Lpoll
 jz .Labort
.Lfillmore:
 or %dx,%dx
 jnz .Lfill
 jmp .Lcommand
.Lliteral:
 lodsb
 mov %al,%es:1(%di)
 add $2,%di
 dec %bx
 jnz .Lliteralmore
 call .Lpoll
 jz .Labort
.Lliteralmore:
 dec %dx
 jnz .Lliteral
 jmp .Lcommand
.Ldone:
 mov $1,%ax
 jmp .Lexit
.Labort:
 xor %ax,%ax
.Lexit:
 pop %es
 pop %di
 pop %si
 pop %bx
 pop %bp
 ret
.Lpoll:
 push %ax
 push %bx
 push %cx
 push %dx
 push %si
 push %di
 push %es
 call frame_pump
 or %ax,%ax
 pop %es
 pop %di
 pop %si
 pop %dx
 pop %cx
 pop %bx
 pop %ax
 mov $512,%bx
 ret
.size render_cga_packet,.-render_cga_packet

#endif

/* AX commands, DX byte length. Check every command before VRAM ownership. */
.global validate_packet
.type validate_packet,@function
validate_packet:
 push %bx
 push %si
 push %di
 mov %ax,%si
 mov %dx,%cx
 mov $8000,%di
 cld
.Lchecknext:
 or %cx,%cx
 jz .Lcheckend
 cmp $2,%cx
 jb .Lcheckbad
 lodsw
 sub $2,%cx
 mov %ax,%dx
 and $0x7fff,%dx
 jz .Lcheckbad
 cmp %di,%dx
 ja .Lcheckbad
 sub %dx,%di
 test $0x8000,%ax
 jz .Lcheckliteral
 jcxz .Lcheckbad
 inc %si
 dec %cx
 jmp .Lchecknext
.Lcheckliteral:
 cmp %cx,%dx
 ja .Lcheckbad
 add %dx,%si
 sub %dx,%cx
 jmp .Lchecknext
.Lcheckend:
 or %di,%di
 jnz .Lcheckbad
 mov $1,%ax
 jmp .Lcheckexit
.Lcheckbad:
 xor %ax,%ax
.Lcheckexit:
 pop %di
 pop %si
 pop %bx
 ret
.size validate_packet,.-validate_packet

#ifdef BUDDY_NANOX
/* AX source, DX count, CX byte value. Return the unchanged prefix,
 * exactly as the byte loop did. Pairs never extend beyond count. */
.global equal_prefix
.type equal_prefix,@function
equal_prefix:
 push %bx
 push %si
 push %di
 push %es
 mov %ax,%di
 mov %ax,%si
 mov %dx,%bx
 mov %cx,%ax
 mov %al,%ah
 push %ds
 pop %es
 cld
 mov %dx,%cx
 shr $1,%cx
 jz .Lprefix_tail
 repe scasw
 jne .Lprefix_pair
.Lprefix_tail:
 test $1,%bx
 jz .Lprefix_all
 scasb
 jne .Lprefix_byte
.Lprefix_all:
 mov %bx,%ax
 jmp .Lprefix_done
.Lprefix_pair:
 /* SCASW has already advanced past the mismatching pair. Distinguish
  * its first and second byte without another whole-buffer scan. */
 sub $2,%di
 cmp %al,(%di)
 jne .Lprefix_count
 inc %di
 jmp .Lprefix_count
.Lprefix_byte:
 dec %di
.Lprefix_count:
 mov %di,%ax
 sub %si,%ax
.Lprefix_done:
 pop %es
 pop %di
 pop %si
 pop %bx
 ret
.size equal_prefix,.-equal_prefix

/* AX end (one past), DX count, CX fill byte. Return matching suffix length.
 * Explicit reverse word compares keep DF clear for asynchronous handlers.
 * Odd starts/tails and a mismatch at either byte are bounded by count. */
.global equal_suffix
.type equal_suffix,@function
equal_suffix:
 push %bx
 push %si
 push %di
 mov %ax,%di
 mov %ax,%si
 mov %dx,%bx
 mov %cx,%ax
 mov %al,%ah
 mov %dx,%cx
 shr $1,%cx
 jz .Lsuffix_tail
.Lsuffix_pair:
 cmp %ax,-2(%di)
 jne .Lsuffix_mismatch
 sub $2,%di
 loop .Lsuffix_pair
.Lsuffix_tail:
 test $1,%bx
 jz .Lsuffix_count
 cmp %al,-1(%di)
 jne .Lsuffix_count
 dec %di
 jmp .Lsuffix_count
.Lsuffix_mismatch:
 cmp %al,-1(%di)
 jne .Lsuffix_count
 dec %di
.Lsuffix_count:
 mov %si,%ax
 sub %di,%ax
 pop %di
 pop %si
 pop %bx
 ret
.size equal_suffix,.-equal_suffix
#endif
