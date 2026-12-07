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
2:
    lodsb
    cmpb (%bx),%al
    je 3f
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
3:
    incw %bx
    addw $4,%di
    cmpw %di,%cx
    jne 2b
4:
    popw %es
    popw %bx
    popw %di
    popw %si
    popw %bp
    ret
