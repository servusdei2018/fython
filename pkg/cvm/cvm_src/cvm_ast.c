#include "../cvm_val.h"
#include <ctype.h>
#include <errno.h>
#include <stdlib.h>
#include <string.h>

/*
 * Native C _ast module and fast recursive-descent literal parser for
 * compile(source, filename, mode="eval", flags=PyCF_ONLY_AST).
 *
 * Covers all Python 3.15 _ast node classes natively in C so Lib/ast.py
 * (`from _ast import *`), ast.literal_eval, and ast.parse work with zero
 * .py overlays and zero CGO crossings on literal expressions.
 */

enum : int64_t {
    CVM_PYCF_ONLY_AST             = 0x400,
    CVM_PYCF_TYPE_COMMENTS        = 0x1000,
    CVM_PYCF_ALLOW_TOP_LEVEL_AWAIT = 0x2000,
    CVM_PYCF_OPTIMIZED_AST        = 0x8400,
};

typedef struct CvmAstSpec {
    const char *name;
    const char *base;       /* NULL -> AST */
    const char *fields;     /* comma-separated field names, or "" */
    const char *opt_fields; /* comma-separated optional non-list fields (class default None) */
    uint8_t     has_pos;    /* 1 -> _attributes = ('lineno', 'col_offset', 'end_lineno', 'end_col_offset') */
    const char *ftypes;     /* comma-separated field type specs for _field_types */
} CvmAstSpec;

/* All 125 Python 3.15 _ast node classes (ordered bases-first). */
static const CvmAstSpec kAstSpecs[] = {
    { "alias",            NULL,            "name,asname",                                                 "asname",                         1 , "name:str,asname:str?" },
    { "arg",              NULL,            "arg,annotation,type_comment",                                 "annotation,type_comment",        1 , "arg:str,annotation:expr?,type_comment:str?" },
    { "arguments",        NULL,            "posonlyargs,args,vararg,kwonlyargs,kw_defaults,kwarg,defaults","vararg,kwarg",                  0 , "posonlyargs:arg*,args:arg*,vararg:arg?,kwonlyargs:arg*,kw_defaults:expr*,kwarg:arg?,defaults:expr*" },
    { "boolop",           NULL,            "",                                                            "",                               0 , "" },
    { "cmpop",            NULL,            "",                                                            "",                               0 , "" },
    { "comprehension",    NULL,            "target,iter,ifs,is_async",                                    "",                               0 , "target:expr,iter:expr,ifs:expr*,is_async:int" },
    { "excepthandler",    NULL,            "",                                                            "",                               1 , "" },
    { "expr",             NULL,            "",                                                            "",                               1 , "" },
    { "expr_context",     NULL,            "",                                                            "",                               0 , "" },
    { "keyword",          NULL,            "arg,value",                                                   "arg",                            1 , "arg:str?,value:expr" },
    { "match_case",       NULL,            "pattern,guard,body",                                          "guard",                          0 , "pattern:pattern,guard:expr?,body:stmt*" },
    { "mod",              NULL,            "",                                                            "",                               0 , "" },
    { "operator",         NULL,            "",                                                            "",                               0 , "" },
    { "pattern",          NULL,            "",                                                            "",                               1 , "" },
    { "stmt",             NULL,            "",                                                            "",                               1 , "" },
    { "type_ignore",      NULL,            "",                                                            "",                               0 , "" },
    { "type_param",       NULL,            "",                                                            "",                               1 , "" },
    { "unaryop",          NULL,            "",                                                            "",                               0 , "" },
    { "withitem",         NULL,            "context_expr,optional_vars",                                  "optional_vars",                  0 , "context_expr:expr,optional_vars:expr?" },
    { "Add",              "operator",      "",                                                            "",                               0 , "" },
    { "And",              "boolop",        "",                                                            "",                               0 , "" },
    { "AnnAssign",        "stmt",          "target,annotation,value,simple",                              "value",                          1 , "target:expr,annotation:expr,value:expr?,simple:int" },
    { "Assert",           "stmt",          "test,msg",                                                    "msg",                            1 , "test:expr,msg:expr?" },
    { "Assign",           "stmt",          "targets,value,type_comment",                                  "type_comment",                   1 , "targets:expr*,value:expr,type_comment:str?" },
    { "AsyncFor",         "stmt",          "target,iter,body,orelse,type_comment",                        "type_comment",                   1 , "target:expr,iter:expr,body:stmt*,orelse:stmt*,type_comment:str?" },
    { "AsyncFunctionDef", "stmt",          "name,args,body,decorator_list,returns,type_comment,type_params","returns,type_comment",         1 , "name:str,args:arguments,body:stmt*,decorator_list:expr*,returns:expr?,type_comment:str?,type_params:type_param*" },
    { "AsyncWith",        "stmt",          "items,body,type_comment",                                     "type_comment",                   1 , "items:withitem*,body:stmt*,type_comment:str?" },
    { "Attribute",        "expr",          "value,attr,ctx",                                              "",                               1 , "value:expr,attr:str,ctx:expr_context" },
    { "AugAssign",        "stmt",          "target,op,value",                                             "",                               1 , "target:expr,op:operator,value:expr" },
    { "Await",            "expr",          "value",                                                       "",                               1 , "value:expr" },
    { "BinOp",            "expr",          "left,op,right",                                               "",                               1 , "left:expr,op:operator,right:expr" },
    { "BitAnd",           "operator",      "",                                                            "",                               0 , "" },
    { "BitOr",            "operator",      "",                                                            "",                               0 , "" },
    { "BitXor",           "operator",      "",                                                            "",                               0 , "" },
    { "BoolOp",           "expr",          "op,values",                                                   "",                               1 , "op:boolop,values:expr*" },
    { "Break",            "stmt",          "",                                                            "",                               1 , "" },
    { "Call",             "expr",          "func,args,keywords",                                          "",                               1 , "func:expr,args:expr*,keywords:keyword*" },
    { "ClassDef",         "stmt",          "name,bases,keywords,body,decorator_list,type_params",         "",                               1 , "name:str,bases:expr*,keywords:keyword*,body:stmt*,decorator_list:expr*,type_params:type_param*" },
    { "Compare",          "expr",          "left,ops,comparators",                                        "",                               1 , "left:expr,ops:cmpop*,comparators:expr*" },
    { "Constant",         "expr",          "value,kind",                                                  "kind",                           1 , "value:object,kind:str?" },
    { "Continue",         "stmt",          "",                                                            "",                               1 , "" },
    { "Del",              "expr_context",  "",                                                            "",                               0 , "" },
    { "Delete",           "stmt",          "targets",                                                     "",                               1 , "targets:expr*" },
    { "Dict",             "expr",          "keys,values",                                                 "",                               1 , "keys:expr*,values:expr*" },
    { "DictComp",         "expr",          "key,value,generators",                                        "value",                          1 , "key:expr,value:expr?,generators:comprehension*" },
    { "Div",              "operator",      "",                                                            "",                               0 , "" },
    { "Eq",               "cmpop",         "",                                                            "",                               0 , "" },
    { "ExceptHandler",    "excepthandler", "type,name,body",                                              "type,name",                      1 , "type:expr?,name:str?,body:stmt*" },
    { "Expr",             "stmt",          "value",                                                       "",                               1 , "value:expr" },
    { "Expression",       "mod",           "body",                                                        "",                               0 , "body:expr" },
    { "FloorDiv",         "operator",      "",                                                            "",                               0 , "" },
    { "For",              "stmt",          "target,iter,body,orelse,type_comment",                        "type_comment",                   1 , "target:expr,iter:expr,body:stmt*,orelse:stmt*,type_comment:str?" },
    { "FormattedValue",   "expr",          "value,conversion,format_spec",                                "format_spec",                    1 , "value:expr,conversion:int,format_spec:expr?" },
    { "FunctionDef",      "stmt",          "name,args,body,decorator_list,returns,type_comment,type_params","returns,type_comment",         1 , "name:str,args:arguments,body:stmt*,decorator_list:expr*,returns:expr?,type_comment:str?,type_params:type_param*" },
    { "FunctionType",     "mod",           "argtypes,returns",                                            "",                               0 , "argtypes:expr*,returns:expr" },
    { "GeneratorExp",     "expr",          "elt,generators",                                              "",                               1 , "elt:expr,generators:comprehension*" },
    { "Global",           "stmt",          "names",                                                       "",                               1 , "names:str*" },
    { "Gt",               "cmpop",         "",                                                            "",                               0 , "" },
    { "GtE",              "cmpop",         "",                                                            "",                               0 , "" },
    { "If",               "stmt",          "test,body,orelse",                                            "",                               1 , "test:expr,body:stmt*,orelse:stmt*" },
    { "IfExp",            "expr",          "test,body,orelse",                                            "",                               1 , "test:expr,body:expr,orelse:expr" },
    { "Import",           "stmt",          "names,is_lazy",                                               "is_lazy",                        1 , "names:alias*,is_lazy:int?" },
    { "ImportFrom",       "stmt",          "module,names,level,is_lazy",                                  "module,level,is_lazy",           1 , "module:str?,names:alias*,level:int?,is_lazy:int?" },
    { "In",               "cmpop",         "",                                                            "",                               0 , "" },
    { "Interactive",      "mod",           "body",                                                        "",                               0 , "body:stmt*" },
    { "Interpolation",    "expr",          "value,str,conversion,format_spec",                            "format_spec",                    1 , "value:expr,str:object,conversion:int,format_spec:expr?" },
    { "Invert",           "unaryop",       "",                                                            "",                               0 , "" },
    { "Is",               "cmpop",         "",                                                            "",                               0 , "" },
    { "IsNot",            "cmpop",         "",                                                            "",                               0 , "" },
    { "JoinedStr",        "expr",          "values",                                                      "",                               1 , "values:expr*" },
    { "LShift",           "operator",      "",                                                            "",                               0 , "" },
    { "Lambda",           "expr",          "args,body",                                                   "",                               1 , "args:arguments,body:expr" },
    { "List",             "expr",          "elts,ctx",                                                    "",                               1 , "elts:expr*,ctx:expr_context" },
    { "ListComp",         "expr",          "elt,generators",                                              "",                               1 , "elt:expr,generators:comprehension*" },
    { "Load",             "expr_context",  "",                                                            "",                               0 , "" },
    { "Lt",               "cmpop",         "",                                                            "",                               0 , "" },
    { "LtE",              "cmpop",         "",                                                            "",                               0 , "" },
    { "MatMult",          "operator",      "",                                                            "",                               0 , "" },
    { "Match",            "stmt",          "subject,cases",                                               "",                               1 , "subject:expr,cases:match_case*" },
    { "MatchAs",          "pattern",       "pattern,name",                                                "pattern,name",                   1 , "pattern:pattern?,name:str?" },
    { "MatchClass",       "pattern",       "cls,patterns,kwd_attrs,kwd_patterns",                         "",                               1 , "cls:expr,patterns:pattern*,kwd_attrs:str*,kwd_patterns:pattern*" },
    { "MatchMapping",     "pattern",       "keys,patterns,rest",                                          "rest",                           1 , "keys:expr*,patterns:pattern*,rest:str?" },
    { "MatchOr",          "pattern",       "patterns",                                                    "",                               1 , "patterns:pattern*" },
    { "MatchSequence",    "pattern",       "patterns",                                                    "",                               1 , "patterns:pattern*" },
    { "MatchSingleton",   "pattern",       "value",                                                       "",                               1 , "value:object" },
    { "MatchStar",        "pattern",       "name",                                                        "name",                           1 , "name:str?" },
    { "MatchValue",       "pattern",       "value",                                                       "",                               1 , "value:expr" },
    { "Mod",              "operator",      "",                                                            "",                               0 , "" },
    { "Module",           "mod",           "body,type_ignores",                                           "",                               0 , "body:stmt*,type_ignores:type_ignore*" },
    { "Mult",             "operator",      "",                                                            "",                               0 , "" },
    { "Name",             "expr",          "id,ctx",                                                      "",                               1 , "id:str,ctx:expr_context" },
    { "NamedExpr",        "expr",          "target,value",                                                "",                               1 , "target:expr,value:expr" },
    { "Nonlocal",         "stmt",          "names",                                                       "",                               1 , "names:str*" },
    { "Not",              "unaryop",       "",                                                            "",                               0 , "" },
    { "NotEq",            "cmpop",         "",                                                            "",                               0 , "" },
    { "NotIn",            "cmpop",         "",                                                            "",                               0 , "" },
    { "Or",               "boolop",        "",                                                            "",                               0 , "" },
    { "ParamSpec",        "type_param",    "name,default_value",                                          "default_value",                  1 , "name:str,default_value:expr?" },
    { "Pass",             "stmt",          "",                                                            "",                               1 , "" },
    { "Pow",              "operator",      "",                                                            "",                               0 , "" },
    { "RShift",           "operator",      "",                                                            "",                               0 , "" },
    { "Raise",            "stmt",          "exc,cause",                                                   "exc,cause",                      1 , "exc:expr?,cause:expr?" },
    { "Return",           "stmt",          "value",                                                       "value",                          1 , "value:expr?" },
    { "Set",              "expr",          "elts",                                                        "",                               1 , "elts:expr*" },
    { "SetComp",          "expr",          "elt,generators",                                              "",                               1 , "elt:expr,generators:comprehension*" },
    { "Slice",            "expr",          "lower,upper,step",                                            "lower,upper,step",               1 , "lower:expr?,upper:expr?,step:expr?" },
    { "Starred",          "expr",          "value,ctx",                                                   "",                               1 , "value:expr,ctx:expr_context" },
    { "Store",            "expr_context",  "",                                                            "",                               0 , "" },
    { "Sub",              "operator",      "",                                                            "",                               0 , "" },
    { "Subscript",        "expr",          "value,slice,ctx",                                             "",                               1 , "value:expr,slice:expr,ctx:expr_context" },
    { "TemplateStr",      "expr",          "values",                                                      "",                               1 , "values:expr*" },
    { "Try",              "stmt",          "body,handlers,orelse,finalbody",                              "",                               1 , "body:stmt*,handlers:excepthandler*,orelse:stmt*,finalbody:stmt*" },
    { "TryStar",          "stmt",          "body,handlers,orelse,finalbody",                              "",                               1 , "body:stmt*,handlers:excepthandler*,orelse:stmt*,finalbody:stmt*" },
    { "Tuple",            "expr",          "elts,ctx",                                                    "",                               1 , "elts:expr*,ctx:expr_context" },
    { "TypeAlias",        "stmt",          "name,type_params,value",                                      "",                               1 , "name:expr,type_params:type_param*,value:expr" },
    { "TypeIgnore",       "type_ignore",   "lineno,tag",                                                  "",                               0 , "lineno:int,tag:str" },
    { "TypeVar",          "type_param",    "name,bound,default_value",                                    "bound,default_value",            1 , "name:str,bound:expr?,default_value:expr?" },
    { "TypeVarTuple",     "type_param",    "name,default_value",                                          "default_value",                  1 , "name:str,default_value:expr?" },
    { "UAdd",             "unaryop",       "",                                                            "",                               0 , "" },
    { "USub",             "unaryop",       "",                                                            "",                               0 , "" },
    { "UnaryOp",          "expr",          "op,operand",                                                  "",                               1 , "op:unaryop,operand:expr" },
    { "While",            "stmt",          "test,body,orelse",                                            "",                               1 , "test:expr,body:stmt*,orelse:stmt*" },
    { "With",             "stmt",          "items,body,type_comment",                                     "type_comment",                   1 , "items:withitem*,body:stmt*,type_comment:str?" },
    { "Yield",            "expr",          "value",                                                       "value",                          1 , "value:expr?" },
    { "YieldFrom",        "expr",          "value",                                                       "",                               1 , "value:expr" },
};

static CvmValue ast_csv_to_tuple(CvmVM *vm, const char *csv) {
    if (csv == NULL || csv[0] == '\0') {
        CvmTuple *empty = cvm_tuple_new(vm, 0);
        cvm_tuple_finalize_gc(vm, empty);
        return cvm_from_obj(empty);
    }
    uint16_t count = 1;
    for (const char *p = csv; *p != '\0'; p++) {
        if (*p == ',') count++;
    }
    CvmTuple *t = cvm_tuple_new(vm, count);
    uint16_t idx = 0;
    const char *start = csv;
    for (const char *p = csv;; p++) {
        if (*p == ',' || *p == '\0') {
            t->items[idx++] = cvm_string_new_ascii(vm, start, (uint32_t)(p - start));
            if (*p == '\0') break;
            start = p + 1;
        }
    }
    cvm_tuple_finalize_gc(vm, t);
    return cvm_from_obj(t);
}

static CvmValue ast_node_init(CvmVM *vm, const CvmValue *args, uint32_t argc, CvmDict *kwargs) {
    if (argc < 1 || !cvm_is_obj(args[0]) || cvm_as_obj(args[0])->kind != CVM_OBJ_INSTANCE) {
        cvm_set_exception(vm, "TypeError", "AST.__init__() requires an AST instance");
        return CVM_UNBOUND;
    }
    CvmInstance *self = (CvmInstance *)cvm_as_obj(args[0]);
    uint32_t npos = argc - 1U;
    if (npos > 0U) {
        CvmValue kf = cvm_string_new_ascii(vm, "_fields", 7);
        CvmValue fields_v = cvm_type_lookup_mro(self->type, kf);
        cvm_decref(vm, kf);
        if (fields_v != CVM_UNBOUND && cvm_is_obj(fields_v) &&
            cvm_as_obj(fields_v)->kind == CVM_OBJ_TUPLE) {
            CvmTuple *ft = (CvmTuple *)cvm_as_obj(fields_v);
            if (npos > (uint32_t)ft->len) {
                cvm_set_exception(vm, "TypeError", "AST constructor takes at most _fields positional arguments");
                return CVM_UNBOUND;
            }
            for (uint32_t i = 0; i < npos; i++) {
                if (!cvm_setattr(vm, args[0], ft->items[i], args[i + 1U])) {
                    return CVM_UNBOUND;
                }
            }
        }
    }
    if (kwargs != NULL && kwargs->count > 0U) {
        uint32_t nent = cvm_dict_nentries(kwargs);
        for (uint32_t i = 0; i < nent; i++) {
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (cvm_dict_entry_at_idx(kwargs, i, &k, &v)) {
                if (!cvm_setattr(vm, args[0], k, v)) {
                    return CVM_UNBOUND;
                }
            }
        }
    }
    return CVM_NONE;
}

static void ast_dict_set_cstr(CvmVM *vm, CvmDict *d, const char *key, CvmValue val_owned) {
    CvmValue k = cvm_string_new_ascii(vm, key, (uint32_t)strlen(key));
    cvm_dict_set(vm, d, k, val_owned);
    cvm_decref(vm, k);
    cvm_decref(vm, val_owned);
}

static CvmType *ast_make_subclass(CvmVM *vm, const char *name, CvmType *base,
                                  const char *fields_csv, const char *opt_fields_csv,
                                  uint8_t has_pos, CvmValue pos_attrs_tuple,
                                  CvmValue empty_tuple, CvmValue mod_name_ast) {
    CvmDict *cd = cvm_dict_new(vm, 8);
    CvmValue k_mod = cvm_string_new_ascii(vm, "__module__", 10);
    cvm_dict_set(vm, cd, k_mod, mod_name_ast);
    cvm_decref(vm, k_mod);

    CvmValue fields_t = (fields_csv != NULL && fields_csv[0] != '\0')
                            ? ast_csv_to_tuple(vm, fields_csv)
                            : (cvm_incref(empty_tuple), empty_tuple);
    CvmValue k_fields = cvm_string_new_ascii(vm, "_fields", 7);
    CvmValue k_match = cvm_string_new_ascii(vm, "__match_args__", 14);
    cvm_dict_set(vm, cd, k_fields, fields_t);
    cvm_dict_set(vm, cd, k_match, fields_t);
    cvm_decref(vm, k_fields);
    cvm_decref(vm, k_match);
    cvm_decref(vm, fields_t);

    CvmValue k_attrs = cvm_string_new_ascii(vm, "_attributes", 11);
    cvm_dict_set(vm, cd, k_attrs, has_pos ? pos_attrs_tuple : empty_tuple);
    cvm_decref(vm, k_attrs);

    if (has_pos) {
        CvmValue k_el = cvm_string_new_ascii(vm, "end_lineno", 10);
        CvmValue k_ec = cvm_string_new_ascii(vm, "end_col_offset", 14);
        cvm_dict_set(vm, cd, k_el, CVM_NONE);
        cvm_dict_set(vm, cd, k_ec, CVM_NONE);
        cvm_decref(vm, k_el);
        cvm_decref(vm, k_ec);
    }

    if (opt_fields_csv != NULL && opt_fields_csv[0] != '\0') {
        const char *start = opt_fields_csv;
        for (const char *p = opt_fields_csv;; p++) {
            if (*p == ',' || *p == '\0') {
                CvmValue k_opt = cvm_string_new_ascii(vm, start, (uint32_t)(p - start));
                cvm_dict_set(vm, cd, k_opt, CVM_NONE);
                cvm_decref(vm, k_opt);
                if (*p == '\0') break;
                start = p + 1;
            }
        }
    }

    CvmTuple *bases = cvm_tuple_new(vm, 1);
    bases->items[0] = cvm_from_obj(base);
    cvm_incref(bases->items[0]);
    CvmValue tname = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    CvmType *tp = cvm_type_new(vm, tname, bases, cd, vm->type_type,
                               CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE |
                                   CVM_TPFLAG_DEFAULT_GETATTR | CVM_TPFLAG_DEFAULT_NEW);
    cvm_decref(vm, tname);
    cvm_decref(vm, cvm_from_obj(bases));
    cvm_decref(vm, cvm_from_obj(cd));
    return tp;
}

static CvmValue ast_lookup_type_name(CvmVM *vm, CvmDict *moddict, const char *s, uint32_t len) {
    CvmValue out = CVM_UNBOUND;
    if (len == 3 && memcmp(s, "str", 3) == 0) {
        out = cvm_from_obj(vm->type_str);
    } else if (len == 3 && memcmp(s, "int", 3) == 0) {
        out = cvm_from_obj(vm->type_int);
    } else if (len == 6 && memcmp(s, "object", 6) == 0) {
        out = cvm_from_obj(vm->type_object);
    } else {
        CvmValue key = cvm_string_new_ascii(vm, s, len);
        CvmValue tv = CVM_UNBOUND;
        if (cvm_dict_get_str(moddict, key, &tv)) out = tv;
        cvm_decref(vm, key);
    }
    if (out == CVM_UNBOUND || !cvm_is_obj(out)) out = cvm_from_obj(vm->type_object);
    cvm_incref(out);
    return out;
}

static void ast_attach_field_types(CvmVM *vm, CvmDict *moddict, const char *spec, CvmType *tp) {
    CvmDict *ft = cvm_dict_new(vm, 8);
    if (spec != NULL && spec[0] != '\0') {
        const char *p = spec;
        while (*p != '\0') {
            const char *ent_end = p;
            while (*ent_end != '\0' && *ent_end != ',') ent_end++;
            const char *colon = p;
            while (colon < ent_end && *colon != ':') colon++;
            if (colon < ent_end) {
                uint32_t name_len = (uint32_t)(colon - p);
                const char *ts = colon + 1;
                const char *te = ent_end;
                bool is_list = false, is_opt = false;
                while (te > ts && (te[-1] == '*' || te[-1] == '?')) {
                    if (te[-1] == '*') is_list = true;
                    if (te[-1] == '?') is_opt = true;
                    te--;
                }
                CvmValue fname = cvm_string_new_ascii(vm, p, name_len);
                CvmValue base = ast_lookup_type_name(vm, moddict, ts, (uint32_t)(te - ts));
                CvmValue ftype = base;
                cvm_incref(base);
                if (is_list) {
                    CvmValue list_tp = cvm_from_obj(vm->type_list);
                    CvmValue alias = cvm_make_generic_alias(vm, list_tp, base);
                    cvm_decref(vm, ftype);
                    ftype = alias;
                }
                if (is_opt && !is_list) {
                    CvmValue uni = cvm_make_union2(vm, ftype, CVM_NONE);
                    cvm_decref(vm, ftype);
                    ftype = uni;
                }
                cvm_dict_set(vm, ft, fname, ftype);
                cvm_decref(vm, fname);
                cvm_decref(vm, base);
                cvm_decref(vm, ftype);
            }
            p = (*ent_end == ',') ? ent_end + 1 : ent_end;
        }
    }
    CvmValue kft = cvm_string_new_ascii(vm, "_field_types", 12);
    cvm_dict_set(vm, tp->dict, kft, cvm_from_obj(ft));
    cvm_decref(vm, kft);
    cvm_decref(vm, cvm_from_obj(ft));
}

static void cvm_ast_ensure_init(CvmVM *vm) {
    if (vm->ast_module != CVM_UNBOUND && vm->ast_module != 0) {
        return;
    }
    CvmValue mname = cvm_string_new_ascii(vm, "_ast", 4);
    CvmModule *mod = cvm_module_new(vm, mname);
    cvm_decref(vm, mname);
    vm->ast_module = cvm_from_obj(mod);

    CvmValue mod_name_ast = cvm_string_new_ascii(vm, "ast", 3);
    CvmValue empty_tuple = ast_csv_to_tuple(vm, "");
    CvmValue pos_attrs_tuple = ast_csv_to_tuple(vm, "lineno,col_offset,end_lineno,end_col_offset");

    /* Base class AST */
    CvmDict *ad = cvm_dict_new(vm, 16);
    CvmValue k_mod = cvm_string_new_ascii(vm, "__module__", 10);
    cvm_dict_set(vm, ad, k_mod, mod_name_ast);
    cvm_decref(vm, k_mod);
    CvmValue k_f = cvm_string_new_ascii(vm, "_fields", 7);
    CvmValue k_a = cvm_string_new_ascii(vm, "_attributes", 11);
    CvmValue k_m = cvm_string_new_ascii(vm, "__match_args__", 14);
    CvmValue k_doc = cvm_string_new_ascii(vm, "__doc__", 7);
    cvm_dict_set(vm, ad, k_f, empty_tuple);
    cvm_dict_set(vm, ad, k_a, empty_tuple);
    cvm_dict_set(vm, ad, k_m, empty_tuple);
    cvm_dict_set(vm, ad, k_doc, CVM_NONE);
    cvm_decref(vm, k_f);
    cvm_decref(vm, k_a);
    cvm_decref(vm, k_m);
    cvm_decref(vm, k_doc);

    CvmValue init_name = cvm_string_new_ascii(vm, "__init__", 8);
    CvmMethodDescr *init_d = cvm_method_descr_new(vm, ast_node_init, init_name, NULL);
    cvm_dict_set(vm, ad, init_name, cvm_from_obj(init_d));
    cvm_decref(vm, cvm_from_obj(init_d));
    cvm_decref(vm, init_name);

    CvmTuple *obj_bases = cvm_tuple_new(vm, 1);
    obj_bases->items[0] = cvm_from_obj(vm->type_object);
    cvm_incref(obj_bases->items[0]);
    CvmValue ast_name = cvm_string_new_ascii(vm, "AST", 3);
    CvmType *ast_type = cvm_type_new(vm, ast_name, obj_bases, ad, vm->type_type,
                                     CVM_TPFLAG_HEAPTYPE | CVM_TPFLAG_BASETYPE |
                                         CVM_TPFLAG_DEFAULT_GETATTR | CVM_TPFLAG_DEFAULT_NEW);
    cvm_decref(vm, cvm_from_obj(obj_bases));
    cvm_decref(vm, cvm_from_obj(ad));
    cvm_dict_set(vm, mod->dict, ast_name, cvm_from_obj(ast_type));
    cvm_decref(vm, ast_name);
    vm->type_ast_base = ast_type; /* owns ref */

    /* Create all 125 Python 3.15 _ast subclasses */
    size_t nspecs = sizeof(kAstSpecs) / sizeof(kAstSpecs[0]);
    for (size_t i = 0; i < nspecs; i++) {
        const CvmAstSpec *sp = &kAstSpecs[i];
        CvmType *base_tp = ast_type;
        if (sp->base != NULL) {
            CvmValue kb = cvm_string_new_ascii(vm, sp->base, (uint32_t)strlen(sp->base));
            CvmValue bv = CVM_UNBOUND;
            if (cvm_dict_get_str(mod->dict, kb, &bv) && cvm_is_obj(bv) &&
                cvm_as_obj(bv)->kind == CVM_OBJ_TYPE) {
                base_tp = (CvmType *)cvm_as_obj(bv);
            }
            cvm_decref(vm, kb);
        }
        CvmType *tp = ast_make_subclass(vm, sp->name, base_tp, sp->fields, sp->opt_fields,
                                        sp->has_pos, pos_attrs_tuple, empty_tuple, mod_name_ast);
        ast_dict_set_cstr(vm, mod->dict, sp->name, cvm_from_obj(tp));
    }
    for (size_t i = 0; i < nspecs; i++) {
        const CvmAstSpec *sp = &kAstSpecs[i];
        CvmValue k = cvm_string_new_ascii(vm, sp->name, (uint32_t)strlen(sp->name));
        CvmValue tv = CVM_UNBOUND;
        bool found = cvm_dict_get_str(mod->dict, k, &tv);
        cvm_decref(vm, k);
        if (found && cvm_is_obj(tv) && cvm_as_obj(tv)->kind == CVM_OBJ_TYPE) {
            ast_attach_field_types(vm, mod->dict, sp->ftypes, (CvmType *)cvm_as_obj(tv));
        }
    }

    /* Compile flags */
    ast_dict_set_cstr(vm, mod->dict, "PyCF_ONLY_AST", cvm_from_smi(CVM_PYCF_ONLY_AST));
    ast_dict_set_cstr(vm, mod->dict, "PyCF_TYPE_COMMENTS", cvm_from_smi(CVM_PYCF_TYPE_COMMENTS));
    ast_dict_set_cstr(vm, mod->dict, "PyCF_ALLOW_TOP_LEVEL_AWAIT", cvm_from_smi(CVM_PYCF_ALLOW_TOP_LEVEL_AWAIT));
    ast_dict_set_cstr(vm, mod->dict, "PyCF_OPTIMIZED_AST", cvm_from_smi(CVM_PYCF_OPTIMIZED_AST));

    /* Cache core literal AST types (borrowed from mod->dict, kept alive by vm->ast_module) */
    vm->type_ast_expression = cvm_ast_get_type(vm, "Expression");
    vm->type_ast_constant   = cvm_ast_get_type(vm, "Constant");
    vm->type_ast_unaryop    = cvm_ast_get_type(vm, "UnaryOp");
    vm->type_ast_uadd       = cvm_ast_get_type(vm, "UAdd");
    vm->type_ast_usub       = cvm_ast_get_type(vm, "USub");
    vm->type_ast_binop      = cvm_ast_get_type(vm, "BinOp");
    vm->type_ast_add        = cvm_ast_get_type(vm, "Add");
    vm->type_ast_sub        = cvm_ast_get_type(vm, "Sub");
    vm->type_ast_tuple      = cvm_ast_get_type(vm, "Tuple");
    vm->type_ast_list       = cvm_ast_get_type(vm, "List");
    vm->type_ast_dict       = cvm_ast_get_type(vm, "Dict");
    vm->type_ast_set        = cvm_ast_get_type(vm, "Set");
    vm->type_ast_load       = cvm_ast_get_type(vm, "Load");

    /* Reusable stateless operator/ctx singletons */
    vm->ast_load_singleton = cvm_from_obj(cvm_instance_new(vm, vm->type_ast_load));
    vm->ast_uadd_singleton = cvm_from_obj(cvm_instance_new(vm, vm->type_ast_uadd));
    vm->ast_usub_singleton = cvm_from_obj(cvm_instance_new(vm, vm->type_ast_usub));
    vm->ast_add_singleton  = cvm_from_obj(cvm_instance_new(vm, vm->type_ast_add));
    vm->ast_sub_singleton  = cvm_from_obj(cvm_instance_new(vm, vm->type_ast_sub));

    cvm_decref(vm, mod_name_ast);
    cvm_decref(vm, empty_tuple);
    cvm_decref(vm, pos_attrs_tuple);
}

CvmValue cvm_ast_module_new(CvmVM *vm) {
    cvm_ast_ensure_init(vm);
    cvm_incref(vm->ast_module);
    return vm->ast_module;
}

CvmType *cvm_ast_get_type(CvmVM *vm, const char *name) {
    cvm_ast_ensure_init(vm);
    CvmModule *mod = (CvmModule *)cvm_as_obj(vm->ast_module);
    CvmValue k = cvm_string_new_ascii(vm, name, (uint32_t)strlen(name));
    CvmValue v = CVM_UNBOUND;
    if (cvm_dict_get_str(mod->dict, k, &v) && cvm_is_obj(v) &&
        cvm_as_obj(v)->kind == CVM_OBJ_TYPE) {
        cvm_decref(vm, k);
        return (CvmType *)cvm_as_obj(v);
    }
    /* Lazily synthesize any unknown AST subclass so fallback lowering never fails. */
    CvmValue mod_name_ast = cvm_string_new_ascii(vm, "ast", 3);
    CvmValue empty_tuple = ast_csv_to_tuple(vm, "");
    CvmType *tp = ast_make_subclass(vm, name, vm->type_ast_base, "", "", 0,
                                    empty_tuple, empty_tuple, mod_name_ast);
    cvm_dict_set(vm, mod->dict, k, cvm_from_obj(tp));
    cvm_decref(vm, cvm_from_obj(tp)); /* mod->dict owns it */
    cvm_decref(vm, k);
    cvm_decref(vm, mod_name_ast);
    cvm_decref(vm, empty_tuple);
    return tp;
}

void cvm_ast_destroy(CvmVM *vm) {
    CvmValue *singletons[] = {
        &vm->ast_sub_singleton,
        &vm->ast_add_singleton,
        &vm->ast_usub_singleton,
        &vm->ast_uadd_singleton,
        &vm->ast_load_singleton,
    };
    for (size_t i = 0; i < sizeof(singletons) / sizeof(singletons[0]); i++) {
        if (*singletons[i] != 0 && *singletons[i] != CVM_UNBOUND) {
            CvmValue v = *singletons[i];
            *singletons[i] = CVM_UNBOUND;
            cvm_decref(vm, v);
        }
    }
    vm->type_ast_expression = NULL;
    vm->type_ast_constant   = NULL;
    vm->type_ast_unaryop    = NULL;
    vm->type_ast_uadd       = NULL;
    vm->type_ast_usub       = NULL;
    vm->type_ast_binop      = NULL;
    vm->type_ast_add        = NULL;
    vm->type_ast_sub        = NULL;
    vm->type_ast_tuple      = NULL;
    vm->type_ast_list       = NULL;
    vm->type_ast_dict       = NULL;
    vm->type_ast_set        = NULL;
    vm->type_ast_load       = NULL;
    if (vm->type_ast_base != NULL) {
        CvmType *bt = vm->type_ast_base;
        vm->type_ast_base = NULL;
        cvm_decref(vm, cvm_from_obj(bt));
    }
    if (vm->ast_module != 0 && vm->ast_module != CVM_UNBOUND) {
        CvmValue m = vm->ast_module;
        vm->ast_module = CVM_UNBOUND;
        cvm_decref(vm, m);
    }
}

/* --- Fast C Recursive-Descent Literal Expression Parser --- */

typedef struct AstLitParser {
    CvmVM      *vm;
    const char *src;
    uint32_t    len;
    uint32_t    pos;
    uint32_t    depth;
} AstLitParser;

enum {
    CVM_AST_LIT_MAX_DEPTH = 128,
};

static inline bool ast_is_ws(char c) {
    return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v';
}

static inline bool ast_is_ident_cont(char c) {
    return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
           (c >= '0' && c <= '9') || c == '_';
}

static inline void ast_skip_ws(AstLitParser *p) {
    while (p->pos < p->len && ast_is_ws(p->src[p->pos])) {
        p->pos++;
    }
}

static void ast_inst_set_cstr(CvmVM *vm, CvmInstance *inst, const char *attr, CvmValue val_owned) {
    CvmValue k = cvm_string_new_ascii(vm, attr, (uint32_t)strlen(attr));
    cvm_instance_set_slot(vm, inst, k, val_owned, NULL, NULL);
    cvm_decref(vm, k);
    cvm_decref(vm, val_owned);
}

static CvmValue ast_make_constant(CvmVM *vm, CvmValue val_owned) {
    CvmInstance *inst = cvm_instance_new(vm, vm->type_ast_constant);
    ast_inst_set_cstr(vm, inst, "value", val_owned);
    return cvm_from_obj(inst);
}

static int ast_hex_digit(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return 10 + (c - 'a');
    if (c >= 'A' && c <= 'F') return 10 + (c - 'A');
    return -1;
}

static bool ast_buf_ensure(char **buf, size_t *cap, size_t need) {
    if (need <= *cap) return true;
    size_t ncap = (*cap == 0) ? 64 : *cap * 2;
    while (ncap < need) ncap *= 2;
    char *nb = (char *)realloc(*buf, ncap);
    if (!nb) return false;
    *buf = nb;
    *cap = ncap;
    return true;
}

static bool ast_buf_push_utf8(char **buf, size_t *len, size_t *cap, uint32_t cp) {
    if (cp > 0x10FFFFU || (cp >= 0xD800U && cp <= 0xDFFFU)) return false;
    if (!ast_buf_ensure(buf, cap, *len + 4U)) return false;
    char *out = *buf + *len;
    if (cp < 0x80U) {
        out[0] = (char)cp;
        *len += 1;
    } else if (cp < 0x800U) {
        out[0] = (char)(0xC0U | (cp >> 6));
        out[1] = (char)(0x80U | (cp & 0x3FU));
        *len += 2;
    } else if (cp < 0x10000U) {
        out[0] = (char)(0xE0U | (cp >> 12));
        out[1] = (char)(0x80U | ((cp >> 6) & 0x3FU));
        out[2] = (char)(0x80U | (cp & 0x3FU));
        *len += 3;
    } else {
        out[0] = (char)(0xF0U | (cp >> 18));
        out[1] = (char)(0x80U | ((cp >> 12) & 0x3FU));
        out[2] = (char)(0x80U | ((cp >> 6) & 0x3FU));
        out[3] = (char)(0x80U | (cp & 0x3FU));
        *len += 4;
    }
    return true;
}

/* Parse a single string/bytes token at p->pos, appending decoded bytes into *buf.
 * Sets *out_is_bytes (0 = str, 1 = bytes). Returns 1 on success, 0 on bail/error. */
static int ast_parse_one_string(AstLitParser *p, bool *out_is_bytes,
                                char **buf, size_t *blen, size_t *bcap) {
    uint32_t save = p->pos;
    bool is_raw = false;
    bool is_bytes = false;
    bool is_u = false;

    while (p->pos < p->len) {
        char c = p->src[p->pos];
        if ((c == 'r' || c == 'R') && !is_raw && !is_u) {
            is_raw = true;
            p->pos++;
        } else if ((c == 'b' || c == 'B') && !is_bytes && !is_u) {
            is_bytes = true;
            p->pos++;
        } else if ((c == 'u' || c == 'U') && !is_u && !is_raw && !is_bytes) {
            is_u = true;
            p->pos++;
        } else {
            break;
        }
    }
    if (p->pos >= p->len || (p->src[p->pos] != '\'' && p->src[p->pos] != '"')) {
        p->pos = save;
        return 0;
    }
    char quote = p->src[p->pos++];
    bool triple = false;
    if (p->pos + 1U < p->len && p->src[p->pos] == quote && p->src[p->pos + 1U] == quote) {
        triple = true;
        p->pos += 2U;
    }

    *out_is_bytes = is_bytes;

    /* Fast path: plain non-raw, non-triple string without escapes (e.g. packaging markers). */
    if (!triple && !is_raw && !is_bytes) {
        uint32_t start = p->pos;
        while (p->pos < p->len) {
            unsigned char ch = (unsigned char)p->src[p->pos];
            if (ch == (unsigned char)quote) {
                uint32_t seg_len = p->pos - start;
                p->pos++;
                if (seg_len > 0) {
                    if (!ast_buf_ensure(buf, bcap, *blen + seg_len)) {
                        p->pos = save;
                        return 0;
                    }
                    memcpy(*buf + *blen, p->src + start, seg_len);
                    *blen += seg_len;
                }
                return 1;
            }
            if (ch == '\\' || ch == '\n' || ch == '\r') {
                p->pos = start;
                break;
            }
            p->pos++;
        }
    }

    while (p->pos < p->len) {
        unsigned char ch = (unsigned char)p->src[p->pos];
        if (ch == (unsigned char)quote) {
            if (!triple) {
                p->pos++;
                return 1;
            }
            if (p->pos + 2U < p->len && p->src[p->pos + 1U] == quote &&
                p->src[p->pos + 2U] == quote) {
                p->pos += 3U;
                return 1;
            }
        }
        if (!triple && (ch == '\n' || ch == '\r')) {
            p->pos = save;
            return 0;
        }
        if (is_bytes && ch >= 0x80U) {
            p->pos = save;
            return 0;
        }
        if (ch == '\\') {
            if (is_raw) {
                if (!ast_buf_ensure(buf, bcap, *blen + 2U)) { p->pos = save; return 0; }
                (*buf)[(*blen)++] = '\\';
                p->pos++;
                if (p->pos >= p->len) { p->pos = save; return 0; }
                unsigned char next = (unsigned char)p->src[p->pos];
                if (is_bytes && next >= 0x80U) { p->pos = save; return 0; }
                (*buf)[(*blen)++] = (char)next;
                p->pos++;
                continue;
            }
            p->pos++;
            if (p->pos >= p->len) { p->pos = save; return 0; }
            char esc = p->src[p->pos++];
            switch (esc) {
            case '\n': continue;
            case '\r':
                if (p->pos < p->len && p->src[p->pos] == '\n') p->pos++;
                continue;
            case '\\': case '\'': case '"':
                if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; }
                (*buf)[(*blen)++] = esc;
                continue;
            case 'a':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\a'; continue;
            case 'b':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\b'; continue;
            case 'f':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\f'; continue;
            case 'n':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\n'; continue;
            case 'r':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\r'; continue;
            case 't':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\t'; continue;
            case 'v':  if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; } (*buf)[(*blen)++] = '\v'; continue;
            case '0': case '1': case '2': case '3':
            case '4': case '5': case '6': case '7': {
                uint32_t oct = (uint32_t)(esc - '0');
                for (int k = 0; k < 2 && p->pos < p->len; k++) {
                    char oc = p->src[p->pos];
                    if (oc < '0' || oc > '7') break;
                    oct = (oct << 3) | (uint32_t)(oc - '0');
                    p->pos++;
                }
                oct &= 0xFFU;
                if (is_bytes) {
                    if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; }
                    (*buf)[(*blen)++] = (char)oct;
                } else {
                    if (!ast_buf_push_utf8(buf, blen, bcap, oct)) { p->pos = save; return 0; }
                }
                continue;
            }
            case 'x': {
                if (p->pos + 2U > p->len) { p->pos = save; return 0; }
                int d1 = ast_hex_digit(p->src[p->pos]);
                int d2 = ast_hex_digit(p->src[p->pos + 1U]);
                if (d1 < 0 || d2 < 0) { p->pos = save; return 0; }
                p->pos += 2U;
                uint32_t val = (uint32_t)((d1 << 4) | d2);
                if (is_bytes) {
                    if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; }
                    (*buf)[(*blen)++] = (char)val;
                } else {
                    if (!ast_buf_push_utf8(buf, blen, bcap, val)) { p->pos = save; return 0; }
                }
                continue;
            }
            case 'u':
            case 'U': {
                if (is_bytes) {
                    /* In Python bytes literals, \u and \U are kept literally. */
                    if (!ast_buf_ensure(buf, bcap, *blen + 2U)) { p->pos = save; return 0; }
                    (*buf)[(*blen)++] = '\\';
                    (*buf)[(*blen)++] = esc;
                    continue;
                }
                uint32_t ndig = (esc == 'u') ? 4U : 8U;
                if (p->pos + ndig > p->len) { p->pos = save; return 0; }
                uint32_t cp = 0;
                for (uint32_t k = 0; k < ndig; k++) {
                    int d = ast_hex_digit(p->src[p->pos + k]);
                    if (d < 0) { p->pos = save; return 0; }
                    cp = (cp << 4) | (uint32_t)d;
                }
                p->pos += ndig;
                if (!ast_buf_push_utf8(buf, blen, bcap, cp)) { p->pos = save; return 0; }
                continue;
            }
            case 'N':
                /* Named unicode escape \N{...}: delegate to Go parser. */
                p->pos = save;
                return 0;
            default:
                /* Unrecognized escape sequence: keep literal \ + esc (matches Python). */
                if (!ast_buf_ensure(buf, bcap, *blen + 2U)) { p->pos = save; return 0; }
                (*buf)[(*blen)++] = '\\';
                (*buf)[(*blen)++] = esc;
                continue;
            }
        }
        if (ch == '\r' && triple) {
            /* Normalize CRLF / CR in triple-quoted strings to LF. */
            p->pos++;
            if (p->pos < p->len && p->src[p->pos] == '\n') p->pos++;
            if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; }
            (*buf)[(*blen)++] = '\n';
            continue;
        }
        if (!ast_buf_ensure(buf, bcap, *blen + 1U)) { p->pos = save; return 0; }
        (*buf)[(*blen)++] = (char)ch;
        p->pos++;
    }
    p->pos = save;
    return 0;
}

static bool ast_looks_like_string_start(const AstLitParser *p) {
    if (p->pos >= p->len) return false;
    char c = p->src[p->pos];
    if (c == '\'' || c == '"') return true;
    uint32_t q = p->pos;
    if (q < p->len && (c == 'r' || c == 'R' || c == 'b' || c == 'B' || c == 'u' || c == 'U')) {
        q++;
        if (q < p->len && (p->src[q] == '\'' || p->src[q] == '"')) return true;
        if (q < p->len && (p->src[q] == 'r' || p->src[q] == 'R' ||
                           p->src[q] == 'b' || p->src[q] == 'B')) {
            q++;
            if (q < p->len && (p->src[q] == '\'' || p->src[q] == '"')) return true;
        }
    }
    return false;
}

static int ast_parse_string_lit(AstLitParser *p, CvmValue *out_node) {
    /* Ultra-fast stack-only path for single short non-triple, non-escaped string (e.g. 'linux'). */
    if (p->pos < p->len && (p->src[p->pos] == '\'' || p->src[p->pos] == '"')) {
        char q = p->src[p->pos];
        uint32_t start = p->pos + 1U;
        if (!(start + 1U < p->len && p->src[start] == q && p->src[start + 1U] == q)) {
            uint32_t cur = start;
            bool simple = true;
            while (cur < p->len) {
                char ch = p->src[cur];
                if (ch == q) break;
                if (ch == '\\' || ch == '\n' || ch == '\r') { simple = false; break; }
                cur++;
            }
            if (simple && cur < p->len && p->src[cur] == q) {
                uint32_t end_pos = cur + 1U;
                /* Check if followed by another adjacent string literal. */
                uint32_t peek = end_pos;
                while (peek < p->len && ast_is_ws(p->src[peek])) peek++;
                AstLitParser tmp_p = *p;
                tmp_p.pos = peek;
                if (!ast_looks_like_string_start(&tmp_p)) {
                    CvmValue sv = cvm_string_new(p->vm, p->src + start, cur - start);
                    p->pos = end_pos;
                    *out_node = ast_make_constant(p->vm, sv);
                    return 1;
                }
            }
        }
    }

    char *buf = NULL;
    size_t blen = 0;
    size_t bcap = 0;
    bool is_bytes = false;
    if (!ast_parse_one_string(p, &is_bytes, &buf, &blen, &bcap)) {
        free(buf);
        return 0;
    }
    /* Implicit adjacent string concatenation */
    for (;;) {
        uint32_t save = p->pos;
        ast_skip_ws(p);
        if (!ast_looks_like_string_start(p)) {
            p->pos = save;
            break;
        }
        bool next_bytes = false;
        if (!ast_parse_one_string(p, &next_bytes, &buf, &blen, &bcap)) {
            free(buf);
            return 0;
        }
        if (next_bytes != is_bytes) {
            free(buf);
            return 0;
        }
    }

    CvmValue val;
    if (is_bytes) {
        CvmBytes *bv = cvm_bytes_new(p->vm, (const uint8_t *)(buf ? buf : ""), (uint32_t)blen);
        val = cvm_from_obj(bv);
    } else {
        val = cvm_string_new(p->vm, buf ? buf : "", (uint32_t)blen);
    }
    free(buf);
    *out_node = ast_make_constant(p->vm, val);
    return 1;
}

static int ast_parse_number_lit(AstLitParser *p, CvmValue *out_node) {
    uint32_t start = p->pos;
    bool is_float = false;
    int base = 10;

    if (p->src[p->pos] == '0' && p->pos + 1U < p->len) {
        char n = p->src[p->pos + 1U];
        if (n == 'x' || n == 'X') { base = 16; p->pos += 2U; }
        else if (n == 'o' || n == 'O') { base = 8; p->pos += 2U; }
        else if (n == 'b' || n == 'B') { base = 2; p->pos += 2U; }
    }

    char stack_buf[128];
    char *clean = stack_buf;
    size_t clen = 0;
    size_t ccap = sizeof(stack_buf);

    if (base != 10) {
        bool prev_us = false;
        bool has_digit = false;
        while (p->pos < p->len) {
            char c = p->src[p->pos];
            if (c == '_') {
                if (prev_us) goto fail;
                prev_us = true;
                p->pos++;
                continue;
            }
            int d = ast_hex_digit(c);
            if (d >= 0 && d < base) {
                prev_us = false;
                has_digit = true;
                if (clen + 2U >= ccap) {
                    size_t ncap = ccap * 2U;
                    char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
                    if (!nb) goto fail;
                    if (clean == stack_buf) memcpy(nb, stack_buf, clen);
                    clean = nb;
                    ccap = ncap;
                }
                clean[clen++] = c;
                p->pos++;
            } else {
                break;
            }
        }
        if (!has_digit || prev_us) goto fail;
        if (p->pos < p->len && ast_is_ident_cont(p->src[p->pos])) goto fail;
        clean[clen] = '\0';
        CvmValue iv = cvm_bigint_from_str(p->vm, clean, (uint32_t)clen, base);
        if (clean != stack_buf) free(clean);
        if (iv == CVM_UNBOUND) return 0;
        *out_node = ast_make_constant(p->vm, iv);
        return 1;
    }

    /* Decimal int or float */
    bool prev_us = false;
    bool leading_zero = (p->src[p->pos] == '0');
    uint32_t int_digits = 0;
    while (p->pos < p->len) {
        char c = p->src[p->pos];
        if (c == '_') {
            if (int_digits == 0 || prev_us) goto fail;
            prev_us = true;
            p->pos++;
            continue;
        }
        if (c >= '0' && c <= '9') {
            prev_us = false;
            int_digits++;
            if (clen + 2U >= ccap) {
                size_t ncap = ccap * 2U;
                char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
                if (!nb) goto fail;
                if (clean == stack_buf) memcpy(nb, stack_buf, clen);
                clean = nb;
                ccap = ncap;
            }
            clean[clen++] = c;
            p->pos++;
        } else {
            break;
        }
    }
    if (prev_us) goto fail;

    if (p->pos < p->len && p->src[p->pos] == '.') {
        is_float = true;
        if (clen + 2U >= ccap) {
            size_t ncap = ccap * 2U;
            char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
            if (!nb) goto fail;
            if (clean == stack_buf) memcpy(nb, stack_buf, clen);
            clean = nb;
            ccap = ncap;
        }
        clean[clen++] = '.';
        p->pos++;
        uint32_t frac_digits = 0;
        prev_us = false;
        while (p->pos < p->len) {
            char c = p->src[p->pos];
            if (c == '_') {
                if (frac_digits == 0 || prev_us) goto fail;
                prev_us = true;
                p->pos++;
                continue;
            }
            if (c >= '0' && c <= '9') {
                prev_us = false;
                frac_digits++;
                if (clen + 2U >= ccap) {
                    size_t ncap = ccap * 2U;
                    char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
                    if (!nb) goto fail;
                    if (clean == stack_buf) memcpy(nb, stack_buf, clen);
                    clean = nb;
                    ccap = ncap;
                }
                clean[clen++] = c;
                p->pos++;
            } else {
                break;
            }
        }
        if (prev_us || (int_digits == 0 && frac_digits == 0)) goto fail;
    }

    if (p->pos < p->len && (p->src[p->pos] == 'e' || p->src[p->pos] == 'E')) {
        is_float = true;
        if (clen + 3U >= ccap) {
            size_t ncap = ccap * 2U;
            char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
            if (!nb) goto fail;
            if (clean == stack_buf) memcpy(nb, stack_buf, clen);
            clean = nb;
            ccap = ncap;
        }
        clean[clen++] = p->src[p->pos++];
        if (p->pos < p->len && (p->src[p->pos] == '+' || p->src[p->pos] == '-')) {
            clean[clen++] = p->src[p->pos++];
        }
        uint32_t exp_digits = 0;
        prev_us = false;
        while (p->pos < p->len) {
            char c = p->src[p->pos];
            if (c == '_') {
                if (exp_digits == 0 || prev_us) goto fail;
                prev_us = true;
                p->pos++;
                continue;
            }
            if (c >= '0' && c <= '9') {
                prev_us = false;
                exp_digits++;
                if (clen + 2U >= ccap) {
                    size_t ncap = ccap * 2U;
                    char *nb = (clean == stack_buf) ? (char *)malloc(ncap) : (char *)realloc(clean, ncap);
                    if (!nb) goto fail;
                    if (clean == stack_buf) memcpy(nb, stack_buf, clen);
                    clean = nb;
                    ccap = ncap;
                }
                clean[clen++] = c;
                p->pos++;
            } else {
                break;
            }
        }
        if (exp_digits == 0 || prev_us) goto fail;
    }

    /* Imaginary suffix j/J or invalid trailing identifier -> bail to Go */
    if (p->pos < p->len && (ast_is_ident_cont(p->src[p->pos]) || p->src[p->pos] == '.')) {
        goto fail;
    }

    clean[clen] = '\0';
    if (is_float) {
        char *endp = NULL;
        errno = 0;
        double d = strtod(clean, &endp);
        if (endp != clean + clen) goto fail;
        if (clean != stack_buf) free(clean);
        CvmValue fv = cvm_float_new(p->vm, d);
        *out_node = ast_make_constant(p->vm, fv);
        return 1;
    }

    /* Leading zero on multi-digit decimal int is a SyntaxError unless all zeros. */
    if (leading_zero && clen > 1U) {
        for (size_t i = 0; i < clen; i++) {
            if (clean[i] != '0') goto fail;
        }
    }

    CvmValue iv;
    if (clen <= 18U) {
        int64_t val = 0;
        for (size_t i = 0; i < clen; i++) {
            val = val * 10 + (int64_t)(clean[i] - '0');
        }
        iv = cvm_int_from_i64(p->vm, val);
    } else {
        iv = cvm_bigint_from_str(p->vm, clean, (uint32_t)clen, 10);
        if (iv == CVM_UNBOUND) goto fail;
    }
    if (clean != stack_buf) free(clean);
    *out_node = ast_make_constant(p->vm, iv);
    return 1;

fail:
    if (clean != stack_buf) free(clean);
    p->pos = start;
    return 0;
}

static int ast_parse_expr(AstLitParser *p, CvmValue *out_node);

static int ast_parse_list_or_tuple(AstLitParser *p, char close_ch, bool is_list, CvmValue *out_node) {
    CvmVM *vm = p->vm;
    p->pos++; /* consume '[' or '(' */
    ast_skip_ws(p);

    if (p->pos < p->len && p->src[p->pos] == close_ch) {
        p->pos++;
        CvmList *elts = cvm_list_new(vm, 0);
        CvmInstance *inst = cvm_instance_new(vm, is_list ? vm->type_ast_list : vm->type_ast_tuple);
        ast_inst_set_cstr(vm, inst, "elts", cvm_from_obj(elts));
        cvm_incref(vm->ast_load_singleton);
        ast_inst_set_cstr(vm, inst, "ctx", vm->ast_load_singleton);
        *out_node = cvm_from_obj(inst);
        return 1;
    }

    CvmValue first = CVM_UNBOUND;
    if (!ast_parse_expr(p, &first)) return 0;
    ast_skip_ws(p);

    if (!is_list && p->pos < p->len && p->src[p->pos] == close_ch) {
        /* Parenthesized single expression: (expr) */
        p->pos++;
        *out_node = first;
        return 1;
    }

    CvmList *elts = cvm_list_new(vm, 4);
    cvm_list_append(vm, elts, first);
    cvm_decref(vm, first);

    while (p->pos < p->len && p->src[p->pos] == ',') {
        p->pos++;
        ast_skip_ws(p);
        if (p->pos < p->len && p->src[p->pos] == close_ch) {
            break;
        }
        CvmValue elem = CVM_UNBOUND;
        if (!ast_parse_expr(p, &elem)) {
            cvm_decref(vm, cvm_from_obj(elts));
            return 0;
        }
        cvm_list_append(vm, elts, elem);
        cvm_decref(vm, elem);
        ast_skip_ws(p);
    }

    if (p->pos >= p->len || p->src[p->pos] != close_ch) {
        cvm_decref(vm, cvm_from_obj(elts));
        return 0;
    }
    p->pos++;

    CvmInstance *inst = cvm_instance_new(vm, is_list ? vm->type_ast_list : vm->type_ast_tuple);
    ast_inst_set_cstr(vm, inst, "elts", cvm_from_obj(elts));
    cvm_incref(vm->ast_load_singleton);
    ast_inst_set_cstr(vm, inst, "ctx", vm->ast_load_singleton);
    *out_node = cvm_from_obj(inst);
    return 1;
}

static int ast_parse_dict_or_set(AstLitParser *p, CvmValue *out_node) {
    CvmVM *vm = p->vm;
    p->pos++; /* consume '{' */
    ast_skip_ws(p);

    if (p->pos < p->len && p->src[p->pos] == '}') {
        p->pos++;
        CvmInstance *inst = cvm_instance_new(vm, vm->type_ast_dict);
        ast_inst_set_cstr(vm, inst, "keys", cvm_from_obj(cvm_list_new(vm, 0)));
        ast_inst_set_cstr(vm, inst, "values", cvm_from_obj(cvm_list_new(vm, 0)));
        *out_node = cvm_from_obj(inst);
        return 1;
    }

    CvmValue first = CVM_UNBOUND;
    if (!ast_parse_expr(p, &first)) return 0;
    ast_skip_ws(p);

    if (p->pos < p->len && p->src[p->pos] == ':') {
        /* Dict literal */
        p->pos++;
        ast_skip_ws(p);
        CvmValue first_val = CVM_UNBOUND;
        if (!ast_parse_expr(p, &first_val)) {
            cvm_decref(vm, first);
            return 0;
        }
        CvmList *keys = cvm_list_new(vm, 4);
        CvmList *vals = cvm_list_new(vm, 4);
        cvm_list_append(vm, keys, first);
        cvm_decref(vm, first);
        cvm_list_append(vm, vals, first_val);
        cvm_decref(vm, first_val);

        ast_skip_ws(p);
        while (p->pos < p->len && p->src[p->pos] == ',') {
            p->pos++;
            ast_skip_ws(p);
            if (p->pos < p->len && p->src[p->pos] == '}') break;
            CvmValue k = CVM_UNBOUND, v = CVM_UNBOUND;
            if (!ast_parse_expr(p, &k)) {
                cvm_decref(vm, cvm_from_obj(keys));
                cvm_decref(vm, cvm_from_obj(vals));
                return 0;
            }
            ast_skip_ws(p);
            if (p->pos >= p->len || p->src[p->pos] != ':') {
                cvm_decref(vm, k);
                cvm_decref(vm, cvm_from_obj(keys));
                cvm_decref(vm, cvm_from_obj(vals));
                return 0;
            }
            p->pos++;
            ast_skip_ws(p);
            if (!ast_parse_expr(p, &v)) {
                cvm_decref(vm, k);
                cvm_decref(vm, cvm_from_obj(keys));
                cvm_decref(vm, cvm_from_obj(vals));
                return 0;
            }
            cvm_list_append(vm, keys, k);
            cvm_decref(vm, k);
            cvm_list_append(vm, vals, v);
            cvm_decref(vm, v);
            ast_skip_ws(p);
        }
        if (p->pos >= p->len || p->src[p->pos] != '}') {
            cvm_decref(vm, cvm_from_obj(keys));
            cvm_decref(vm, cvm_from_obj(vals));
            return 0;
        }
        p->pos++;
        CvmInstance *inst = cvm_instance_new(vm, vm->type_ast_dict);
        ast_inst_set_cstr(vm, inst, "keys", cvm_from_obj(keys));
        ast_inst_set_cstr(vm, inst, "values", cvm_from_obj(vals));
        *out_node = cvm_from_obj(inst);
        return 1;
    }

    /* Set literal */
    CvmList *elts = cvm_list_new(vm, 4);
    cvm_list_append(vm, elts, first);
    cvm_decref(vm, first);

    while (p->pos < p->len && p->src[p->pos] == ',') {
        p->pos++;
        ast_skip_ws(p);
        if (p->pos < p->len && p->src[p->pos] == '}') break;
        CvmValue elem = CVM_UNBOUND;
        if (!ast_parse_expr(p, &elem)) {
            cvm_decref(vm, cvm_from_obj(elts));
            return 0;
        }
        cvm_list_append(vm, elts, elem);
        cvm_decref(vm, elem);
        ast_skip_ws(p);
    }
    if (p->pos >= p->len || p->src[p->pos] != '}') {
        cvm_decref(vm, cvm_from_obj(elts));
        return 0;
    }
    p->pos++;
    CvmInstance *inst = cvm_instance_new(vm, vm->type_ast_set);
    ast_inst_set_cstr(vm, inst, "elts", cvm_from_obj(elts));
    *out_node = cvm_from_obj(inst);
    return 1;
}

static int ast_parse_expr(AstLitParser *p, CvmValue *out_node) {
    if (p->depth >= CVM_AST_LIT_MAX_DEPTH) return 0;
    p->depth++;
    ast_skip_ws(p);
    if (p->pos >= p->len) {
        p->depth--;
        return 0;
    }

    int ok = 0;
    char c = p->src[p->pos];
    if (c == '\'' || c == '"' || ast_looks_like_string_start(p)) {
        ok = ast_parse_string_lit(p, out_node);
    } else if ((c >= '0' && c <= '9') ||
               (c == '.' && p->pos + 1U < p->len &&
                p->src[p->pos + 1U] >= '0' && p->src[p->pos + 1U] <= '9')) {
        ok = ast_parse_number_lit(p, out_node);
    } else if (c == '+' || c == '-') {
        p->pos++;
        CvmValue operand = CVM_UNBOUND;
        if (ast_parse_expr(p, &operand)) {
            CvmInstance *inst = cvm_instance_new(p->vm, p->vm->type_ast_unaryop);
            CvmValue op_s = (c == '+') ? p->vm->ast_uadd_singleton : p->vm->ast_usub_singleton;
            cvm_incref(op_s);
            ast_inst_set_cstr(p->vm, inst, "op", op_s);
            ast_inst_set_cstr(p->vm, inst, "operand", operand);
            *out_node = cvm_from_obj(inst);
            ok = 1;
        }
    } else if (c == '(') {
        ok = ast_parse_list_or_tuple(p, ')', false, out_node);
    } else if (c == '[') {
        ok = ast_parse_list_or_tuple(p, ']', true, out_node);
    } else if (c == '{') {
        ok = ast_parse_dict_or_set(p, out_node);
    } else if (c == 'T' && p->pos + 4U <= p->len && memcmp(p->src + p->pos, "True", 4) == 0 &&
               (p->pos + 4U == p->len || !ast_is_ident_cont(p->src[p->pos + 4U]))) {
        p->pos += 4U;
        *out_node = ast_make_constant(p->vm, CVM_TRUE);
        ok = 1;
    } else if (c == 'F' && p->pos + 5U <= p->len && memcmp(p->src + p->pos, "False", 5) == 0 &&
               (p->pos + 5U == p->len || !ast_is_ident_cont(p->src[p->pos + 5U]))) {
        p->pos += 5U;
        *out_node = ast_make_constant(p->vm, CVM_FALSE);
        ok = 1;
    } else if (c == 'N' && p->pos + 4U <= p->len && memcmp(p->src + p->pos, "None", 4) == 0 &&
               (p->pos + 4U == p->len || !ast_is_ident_cont(p->src[p->pos + 4U]))) {
        p->pos += 4U;
        *out_node = ast_make_constant(p->vm, CVM_NONE);
        ok = 1;
    }

    p->depth--;
    return ok;
}

int cvm_ast_try_parse_literal_eval(CvmVM *vm, const char *src, uint32_t len, CvmValue *out_expr) {
    cvm_ast_ensure_init(vm);
    AstLitParser p = {
        .vm = vm,
        .src = src,
        .len = len,
        .pos = 0,
        .depth = 0,
    };
    /* CPython eval mode rejects an indented first token line with
     * IndentationError (blank/comment-only lines are fine). Decline the
     * fast path for indented-token input so the full parser raises. */
    {
        uint32_t q = 0;
        while (q < p.len) {
            uint32_t ls = q;
            while (q < p.len && p.src[q] != '\n' && p.src[q] != '\r') q++;
            uint32_t r = ls;
            while (r < q && (p.src[r] == ' ' || p.src[r] == '\t' || p.src[r] == '\f')) r++;
            if (r < q && p.src[r] != '#') {
                if (r > ls) return 0;
                break;
            }
            if (q < p.len && p.src[q] == '\r' && q + 1U < p.len && p.src[q + 1U] == '\n') q++;
            if (q < p.len) q++;
        }
    }
    ast_skip_ws(&p);
    if (p.pos >= p.len) return 0;

    CvmValue body = CVM_UNBOUND;
    if (!ast_parse_expr(&p, &body)) {
        return 0;
    }
    ast_skip_ws(&p);

    /* Top-level bare tuple (e.g. "1, 2" or "1,") */
    if (p.pos < p.len && p.src[p.pos] == ',') {
        CvmList *elts = cvm_list_new(vm, 4);
        cvm_list_append(vm, elts, body);
        cvm_decref(vm, body);
        while (p.pos < p.len && p.src[p.pos] == ',') {
            p.pos++;
            ast_skip_ws(&p);
            if (p.pos >= p.len) break;
            CvmValue elem = CVM_UNBOUND;
            if (!ast_parse_expr(&p, &elem)) {
                cvm_decref(vm, cvm_from_obj(elts));
                return 0;
            }
            cvm_list_append(vm, elts, elem);
            cvm_decref(vm, elem);
            ast_skip_ws(&p);
        }
        CvmInstance *tup = cvm_instance_new(vm, vm->type_ast_tuple);
        ast_inst_set_cstr(vm, tup, "elts", cvm_from_obj(elts));
        cvm_incref(vm->ast_load_singleton);
        ast_inst_set_cstr(vm, tup, "ctx", vm->ast_load_singleton);
        body = cvm_from_obj(tup);
    }

    /* Guardrail 3: reject any trailing non-whitespace tokens -> fall back to Go pkg/pyast. */
    ast_skip_ws(&p);
    if (p.pos != p.len) {
        cvm_decref(vm, body);
        return 0;
    }

    CvmInstance *expr_mod = cvm_instance_new(vm, vm->type_ast_expression);
    ast_inst_set_cstr(vm, expr_mod, "body", body);
    *out_expr = cvm_from_obj(expr_mod);
    return 1;
}
