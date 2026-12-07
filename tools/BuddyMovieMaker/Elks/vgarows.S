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
