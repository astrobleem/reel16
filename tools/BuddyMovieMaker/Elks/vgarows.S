/* ELKS small-model cdecl. Directly expand a packed RGBI row to two
 * standard VGA mode 13h rows; use the lookup without a bounce buffer. */
.code16
.text
.globl vga_rows
vga_rows:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    movw 4(%bp),%si
    movw 8(%bp),%di
    movw 6(%bp),%bp
    movw $0xa000,%ax
    movw %ax,%es
    leaw 320(%di),%cx
    cld
1:
    lodsb
    xorb %ah,%ah
    shlw %ax
    shlw %ax
    movw %ax,%bx
    addw %bp,%bx
    movw (%bx),%dx
    movw 2(%bx),%ax
    movw %dx,%es:(%di)
    movw %ax,%es:2(%di)
    movw %dx,%es:320(%di)
    movw %ax,%es:322(%di)
    addw $4,%di
    cmpw %di,%cx
    jne 1b
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret

/* Use the last displayed packed byte for each 4-by-2 cell. Do not read
 * video RAM: the previous displayed frame stays in conventional RAM. */
.globl vga_compare_rows
vga_compare_rows:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    /* Find an unchanged row (or prefix) in conventional RAM. Native
     * words test two packed bytes; the final compared word is rechecked. */
    movw 4(%bp),%si
    movw 10(%bp),%di
    pushw %ds
    popw %es
    movw $40,%cx
    cld
    repe cmpsw
    je 4f
    subw $2,%si
    leaw -2(%di),%bx
    subw 4(%bp),%si
    movw %si,%di
    shlw $2,%di
    addw 8(%bp),%di
    addw 4(%bp),%si
    movw 8(%bp),%cx
    addw $320,%cx
    movw 6(%bp),%bp
    movw $0xa000,%ax
    movw %ax,%es
    /* The unchanged prefix ended at a word boundary. Test each next
     * two packed bytes together; mixed pairs use the exact byte writes. */
2:
    movw (%si),%ax
    cmpw (%bx),%ax
    je 3f
    .macro dirty_cell
    lodsb
    cmpb (%bx),%al
    je .Lskip\@
    pushw %bx
    xorb %ah,%ah
    shlw %ax
    shlw %ax
    movw %ax,%bx
    addw %bp,%bx
    movw (%bx),%dx
    movw 2(%bx),%ax
    movw %dx,%es:(%di)
    movw %ax,%es:2(%di)
    movw %dx,%es:320(%di)
    movw %ax,%es:322(%di)
    popw %bx
.Lskip\@:
    incw %bx
    addw $4,%di
    .endm
    dirty_cell
    dirty_cell
    jmp 5f
3:
    addw $2,%si
    addw $2,%bx
    addw $8,%di
5:
    cmpw %di,%cx
    jne 2b
4:
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret

#ifdef REEL16_VGA_REPEAT
.globl vga_rows_once
vga_rows_once:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    movw 4(%bp),%si
    movw 8(%bp),%di
    movw 6(%bp),%bp
    movw $0xa000,%ax
    movw %ax,%es
    leaw 320(%di),%cx
    cld
1:
    lodsb
    xorb %ah,%ah
    shlw %ax
    shlw %ax
    movw %ax,%bx
    addw %bp,%bx
    movw (%bx),%dx
    movw 2(%bx),%ax
    movw %dx,%es:(%di)
    movw %ax,%es:2(%di)
    addw $4,%di
    cmpw %di,%cx
    jne 1b
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret

.globl vga_compare_rows_once
vga_compare_rows_once:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    /* Find an unchanged row (or prefix) in conventional RAM. Native
     * words test two packed bytes; the final compared word is rechecked. */
    movw 4(%bp),%si
    movw 10(%bp),%di
    pushw %ds
    popw %es
    movw $40,%cx
    cld
    repe cmpsw
    je 4f
    subw $2,%si
    leaw -2(%di),%bx
    subw 4(%bp),%si
    movw %si,%di
    shlw $2,%di
    addw 8(%bp),%di
    addw 4(%bp),%si
    movw 8(%bp),%cx
    addw $320,%cx
    movw 6(%bp),%bp
    movw $0xa000,%ax
    movw %ax,%es
    /* The unchanged prefix ended at a word boundary. Test each next
     * two packed bytes together; mixed pairs use the exact byte writes. */
2:
    movw (%si),%ax
    cmpw (%bx),%ax
    je 3f
    .macro dirty_cell_once
    lodsb
    cmpb (%bx),%al
    je .Lskip\@
    pushw %bx
    xorb %ah,%ah
    shlw %ax
    shlw %ax
    movw %ax,%bx
    addw %bp,%bx
    movw (%bx),%dx
    movw 2(%bx),%ax
    movw %dx,%es:(%di)
    movw %ax,%es:2(%di)
    popw %bx
.Lskip\@:
    incw %bx
    addw $4,%di
    .endm
    dirty_cell_once
    dirty_cell_once
    jmp 5f
3:
    addw $2,%si
    addw $2,%bx
    addw $8,%di
5:
    cmpw %di,%cx
    jne 2b
4:
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret

#endif

#ifdef REEL16_VGA_WIDE
/* Real-mode only: bit 15 reads as one on 8086-class, zero on 286+.
 * Only the 386+ real-mode path accepts IOPL bits from POPF.
 * Restore entry FLAGS before returning. No 386 instruction in this probe. */
.globl vga_wide_cpu
vga_wide_cpu:
    pushf
    popw %dx
    xorw %ax,%ax
    testw $0x8000,%dx
    jnz 1f
    movw %dx,%cx
    orw $0x3000,%cx
    pushw %cx
    popf
    pushf
    popw %cx
    andw $0x3000,%cx
    cmpw $0x3000,%cx
    jne 1f
    incw %ax
1:
    pushw %dx
    popf
    ret
/* The 386 path can index the LUT with a scaled register instead of
 * shifting each byte by hand. Use DS explicitly since EBP defaults to
 * SS; keep BX available for the shadow pointer in the compare loop. */
.globl vga_rows_wide
vga_rows_wide:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    movw 4(%bp),%si
    movw 8(%bp),%di
    movzwl 6(%bp),%ebp
    movw $0xa000,%ax
    movw %ax,%es
    leaw 320(%di),%cx
    cld
1:
    lodsb
    movzbl %al,%edx
    movl %ds:(%ebp,%edx,4),%eax
    movl %eax,%es:(%di)
    addw $4,%di
    cmpw %di,%cx
    jne 1b
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret

.globl vga_compare_rows_wide
vga_compare_rows_wide:
    pushw %bp
    movw %sp,%bp
    pushw %si
    pushw %di
    pushw %bx
    pushw %es
    /* Find an unchanged row (or prefix) in conventional RAM. Native
     * words test two packed bytes; the final compared word is rechecked. */
    movw 4(%bp),%si
    movw 10(%bp),%di
    pushw %ds
    popw %es
    movw $40,%cx
    cld
    repe cmpsw
    je 4f
    subw $2,%si
    leaw -2(%di),%bx
    subw 4(%bp),%si
    movw %si,%di
    shlw $2,%di
    addw 8(%bp),%di
    addw 4(%bp),%si
    movw 8(%bp),%cx
    addw $320,%cx
    movzwl 6(%bp),%ebp
    movw $0xa000,%ax
    movw %ax,%es
    /* The unchanged prefix ended at a word boundary. Test each next
     * two packed bytes together; mixed pairs use the exact byte writes. */
2:
    movw (%si),%ax
    cmpw (%bx),%ax
    je 3f
    .macro dirty_cell_wide
    lodsb
    cmpb (%bx),%al
    je .Lskip\@
    movzbl %al,%edx
    movl %ds:(%ebp,%edx,4),%eax
    movl %eax,%es:(%di)
.Lskip\@:
    incw %bx
    addw $4,%di
    .endm
    dirty_cell_wide
    dirty_cell_wide
    jmp 5f
3:
    addw $2,%si
    addw $2,%bx
    addw $8,%di
5:
    cmpw %di,%cx
    jne 2b
4:
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret


#endif
