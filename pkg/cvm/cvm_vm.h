#ifndef CVM_VM_H
#define CVM_VM_H

#include "cvm_opcodes.h"
#include "cvm_val.h"

/*
 * Executes a compiled CvmCodeObject in the VM's globals dictionary.
 * Returns an owned CvmValue reference on success, or CVM_UNBOUND with
 * vm->exc_pending == true on exception.
 */
CvmValue cvm_exec(CvmVM *vm, CvmCodeObject *entry);

#endif /* CVM_VM_H */
