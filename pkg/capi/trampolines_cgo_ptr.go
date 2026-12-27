//go:build cgo

package capi

/*
#include <stdint.h>

extern void *fython_tramp_long_from_long(int64_t v);
extern void *fython_tramp_long_from_ulonglong(uint64_t v);
extern int64_t fython_tramp_long_as_long(void *o);
extern void *fython_tramp_float_from_double(double v);
extern void *fython_tramp_unicode_from_str_size(void *p, int64_t size);
extern uintptr_t fython_tramp_unicode_as_utf8_size(void *o, void *sizePtr);
extern void *fython_tramp_bytes_from_str_size(void *p, int64_t size);
extern uintptr_t fython_tramp_bytes_as_string(void *o);
extern int64_t fython_tramp_bytes_size(void *o);
extern void *fython_tramp_tuple_new(int64_t size);
extern int64_t fython_tramp_tuple_size(void *o);
extern void *fython_tramp_list_new(int64_t size);
extern int32_t fython_tramp_list_append(void *o, void *item);
extern void *fython_tramp_dict_new(void);
extern int32_t fython_tramp_dict_setitem(void *o, void *key, void *valPtr);
extern int32_t fython_tramp_dict_next(void *o, void *pos, void *keyPtr, void *valPtr);
extern uintptr_t fython_tramp_eval_save_thread(void);
extern void fython_tramp_eval_restore_thread(uintptr_t state);
extern void fython_tramp_dealloc(void *o);
extern void *fython_tramp_get_constant_borrowed(uint32_t constantID);
extern void fython_tramp_incref(void *o);
extern void fython_tramp_decref(void *o);
extern void *fython_tramp_py_type(void *o);
extern void *fython_tramp_object_getattr(void *o, void *attrName);
extern int32_t fython_tramp_object_setattr(void *o, void *attrName, void *valPtr);
extern uint64_t fython_tramp_type_get_flags(void *typePtr);
extern void *fython_tramp_type_get_slot(void *typePtr, int32_t slot);
extern int32_t fython_tramp_unicode_eq_utf8_size(void *unicode, void *strPtr, int64_t size);
extern int32_t fython_tramp_object_isinstance(void *instPtr, void *clsPtr);
extern int32_t fython_tramp_set_add(void *setPtr, void *keyPtr);
extern int32_t fython_tramp_dict_getitem_ref(void *dPtr, void *kPtr, void *resultPtr);
extern void *fython_tramp_unicode_new(int64_t size, uint32_t maxchar);
extern void *fython_tramp_object_get_typedata(void *objPtr, void *clsPtr);
extern void *fython_tramp_set_new(void *iterPtr);
extern int32_t fython_tramp_object_generic_setattr(void *oPtr, void *namePtr, void *valPtr);
extern int32_t fython_tramp_object_hasattr(void *oPtr, void *namePtr);
extern int32_t fython_tramp_bytes_resize(void *pvPtr, int64_t newSize);
extern int32_t fython_tramp_dict_setitem_knownhash_lh(void *mp, void *key, void *item, int64_t hash);
extern int32_t fython_tramp_object_richcompare_bool(void *aPtr, void *bPtr, int32_t op);
extern void *fython_tramp_dict_getitem(void *dPtr, void *kPtr);
extern void *fython_tramp_unicode_from_kind_and_data(int32_t kind, void *buf, int64_t size);
extern int64_t fython_tramp_unicode_get_length(void *o);
extern int32_t fython_tramp_dict_setdefault_ref(void *mp, void *key, void *defVal, void *result);
extern void *fython_tramp_dict_getitem_knownhash(void *mp, void *key, int64_t hash);
extern uintptr_t fython_tramp_slot_1(int64_t a0);
extern uintptr_t fython_tramp_slot_3(int64_t a0);
extern int64_t fython_tramp_slot_5(void * a0);
extern int64_t fython_tramp_slot_6(void * a0);
extern uintptr_t fython_tramp_slot_7(int64_t a0);
extern void fython_tramp_slot_9(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_10(double a0, double a1);
extern uintptr_t fython_tramp_slot_11(void * a0);
extern uintptr_t fython_tramp_slot_13(void * a0);
extern uintptr_t fython_tramp_slot_19(int64_t a0, void * a1);
extern uintptr_t fython_tramp_slot_20(void * a0, int64_t a1);
extern int32_t fython_tramp_slot_21(void * a0, int64_t a1, void * a2);
extern uintptr_t fython_tramp_slot_25(void * a0, int64_t a1);
extern int32_t fython_tramp_slot_26(void * a0, int64_t a1, void * a2);
extern int64_t fython_tramp_slot_27(void * a0);
extern int32_t fython_tramp_slot_29(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_30(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_32(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_34(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_35(void * a0);
extern uintptr_t fython_tramp_slot_36(void * a0, void * a1, int64_t a2, void * a3);
extern uintptr_t fython_tramp_slot_37(void * a0, void * a1);
extern int32_t fython_tramp_slot_38(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_39(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_40(void * a0, void * a1, void * a2, void * a3, void * a4);
extern int32_t fython_tramp_slot_41(void * a0, void * a1, int64_t a2, int64_t a3, void * a4);
extern uintptr_t fython_tramp_slot_42(void * a0, void * a1, int64_t a2);
extern uintptr_t fython_tramp_slot_43(void * a0, int32_t a1);
extern uintptr_t fython_tramp_slot_44(void * a0);
extern int32_t fython_tramp_slot_45(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_46(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_47(void * a0, void * a1, int64_t a2);
extern int32_t fython_tramp_slot_48(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_49(void * a0);
extern uintptr_t fython_tramp_slot_50(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_51(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_52(void * a0, int32_t a1);
extern void fython_tramp_slot_53(void * a0, void * a1);
extern void fython_tramp_slot_54(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_55(void);
extern void fython_tramp_slot_56(void);
extern uintptr_t fython_tramp_slot_57(void * a0, void * a1, void * a2, int64_t a3);
extern int32_t fython_tramp_slot_58(void);
extern void fython_tramp_slot_59(int32_t a0);
extern int32_t fython_tramp_slot_63(void * a0, void * a1);
extern int32_t fython_tramp_slot_64(void * a0);
extern uintptr_t fython_tramp_slot_65(void * a0);
extern uintptr_t fython_tramp_slot_66(void * a0, void * a1, void * a2);
extern void fython_tramp_slot_67(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_68(void);
extern uintptr_t fython_tramp_slot_69(void);
extern uintptr_t fython_tramp_slot_70(void * a0);
extern uintptr_t fython_tramp_slot_71(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_72(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_73(void * a0, void * a1, int32_t a2);
extern void fython_tramp_slot_74(void * a0);
extern int32_t fython_tramp_slot_75(void * a0);
extern int64_t fython_tramp_slot_76(void * a0);
extern void fython_tramp_slot_77(int32_t a0, void * a1, void * a2, int32_t a3, uint8_t a4);
extern int32_t fython_tramp_slot_78(void * a0, void * a1, void * a2, int64_t a3, int32_t a4, int32_t a5);
extern int32_t fython_tramp_slot_79(void * a0, uint8_t a1);
extern uintptr_t fython_tramp_slot_80(void * a0, void * a1, void * a2, void * a3);
extern int64_t fython_tramp_slot_81(void * a0);
extern uintptr_t fython_tramp_slot_82(void);
extern int32_t fython_tramp_slot_83(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_84(void * a0, void * a1, void * a2, void * a3);
extern void fython_tramp_slot_85(int32_t a0);
extern void fython_tramp_slot_86(void * a0);
extern void fython_tramp_slot_87(void * a0);
extern uintptr_t fython_tramp_slot_88(void * a0);
extern uintptr_t fython_tramp_slot_90(void * a0);
extern uintptr_t fython_tramp_slot_93(void);
extern int64_t fython_tramp_slot_94(void * a0);
extern int32_t fython_tramp_slot_95(void);
extern int32_t fython_tramp_slot_96(void);
extern int32_t fython_tramp_slot_97(void * a0, void * a1);
extern uint64_t fython_tramp_slot_99(void * a0);
extern int32_t fython_tramp_slot_100(void * a0);
extern uintptr_t fython_tramp_slot_101(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_102(void * a0);
extern uintptr_t fython_tramp_slot_103(void * a0);
extern uintptr_t fython_tramp_slot_104(void * a0);
extern int32_t fython_tramp_slot_107(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_108(void * a0, void * a1, uint64_t a2, void * a3);
extern int32_t fython_tramp_slot_109(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_111(void * a0);
extern uintptr_t fython_tramp_slot_112(void * a0);
extern uintptr_t fython_tramp_slot_113(void * a0);
extern uintptr_t fython_tramp_slot_115(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_116(void * a0, void * a1, int64_t a2, int64_t a3, int64_t a4, void * a5);
extern void fython_tramp_slot_118(void * a0);
extern uintptr_t fython_tramp_slot_119(void * a0);
extern uintptr_t fython_tramp_slot_120(void * a0);
extern uintptr_t fython_tramp_slot_121(void * a0);
extern void fython_tramp_slot_122(void * a0, void * a1);
extern int32_t fython_tramp_slot_123(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_124(void * a0);
extern uintptr_t fython_tramp_slot_125(void * a0);
extern uintptr_t fython_tramp_slot_126(uint64_t a0);
extern uintptr_t fython_tramp_slot_127(void * a0);
extern uintptr_t fython_tramp_slot_128(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_129(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_130(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_131(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_132(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_133(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_134(void * a0);
extern int64_t fython_tramp_slot_135(void * a0);
extern int32_t fython_tramp_slot_137(void * a0, void * a1);
extern int32_t fython_tramp_slot_138(void * a0);
extern uintptr_t fython_tramp_slot_139(void * a0, void * a1, int32_t a2);
extern int64_t fython_tramp_slot_140(void * a0);
extern int32_t fython_tramp_slot_141(void * a0);
extern int32_t fython_tramp_slot_142(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_143(void * a0, int64_t a1, int64_t a2);
extern int64_t fython_tramp_slot_144(void * a0);
extern int64_t fython_tramp_slot_146(int64_t a0, void * a1, void * a2, int64_t a3);
extern int32_t fython_tramp_slot_147(void * a0, void * a1, void * a2, void * a3);
extern int32_t fython_tramp_slot_148(void * a0);
extern uintptr_t fython_tramp_slot_149(void);
extern uintptr_t fython_tramp_slot_150(void * a0);
extern int32_t fython_tramp_slot_151(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_152(void * a0);
extern uintptr_t fython_tramp_slot_153(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_154(void * a0);
extern int64_t fython_tramp_slot_155(void * a0);
extern int32_t fython_tramp_slot_157(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_158(void * a0, int64_t a1);
extern uintptr_t fython_tramp_slot_159(void * a0);
extern uintptr_t fython_tramp_slot_161(void * a0, void * a1, void * a2, void * a3, uint64_t a4);
extern uintptr_t fython_tramp_slot_162(void * a0, void * a1, int64_t a2, void * a3);
extern uintptr_t fython_tramp_slot_163(void * a0, void * a1, void * a2, uint64_t a3);
extern uintptr_t fython_tramp_slot_164(void * a0, void * a1);
extern int32_t fython_tramp_slot_165(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_167(void * a0, void * a1);
extern int32_t fython_tramp_slot_168(void * a0);
extern uintptr_t fython_tramp_slot_169(void * a0);
extern uintptr_t fython_tramp_slot_170(void * a0, void * a1);
extern void fython_tramp_slot_171(void * a0, void * a1);
extern void fython_tramp_slot_172(void * a0, void * a1);
extern void fython_tramp_slot_173(void * a0);
extern int32_t fython_tramp_slot_174(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_175(void * a0);
extern int32_t fython_tramp_slot_176(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_177(void * a0);
extern int32_t fython_tramp_slot_178(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_179(void * a0);
extern uintptr_t fython_tramp_slot_180(void * a0);
extern int32_t fython_tramp_slot_182(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_183(void * a0, int64_t a1, int64_t a2);
extern int32_t fython_tramp_slot_184(void * a0);
extern uintptr_t fython_tramp_slot_185(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_186(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_187(int32_t a0);
extern uintptr_t fython_tramp_slot_188(uint32_t a0);
extern int64_t fython_tramp_slot_189(void * a0, void * a1, int64_t a2, int32_t a3);
extern uintptr_t fython_tramp_slot_190(void * a0, uint64_t a1, int32_t a2);
extern int32_t fython_tramp_slot_191(void * a0, void * a1, void * a2, void * a3);
extern int32_t fython_tramp_slot_192(void * a0, void * a1, int64_t a2);
extern uintptr_t fython_tramp_slot_193(int32_t a0, void * a1, int64_t a2);
extern uintptr_t fython_tramp_slot_194(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_195(void * a0, void * a1, uint64_t a2, void * a3);
extern uintptr_t fython_tramp_slot_196(void * a0);
extern int32_t fython_tramp_slot_198(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_199(void * a0, void * a1);
extern int64_t fython_tramp_slot_200(void * a0, int64_t a1);
extern uintptr_t fython_tramp_slot_201(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_202(void * a0, int64_t a1);
extern uintptr_t fython_tramp_slot_203(uint32_t a0);
extern uintptr_t fython_tramp_slot_204(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_205(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_207(void * a0);
extern uintptr_t fython_tramp_slot_208(void * a0);
extern int64_t fython_tramp_slot_209(void * a0, int64_t a1);
extern uintptr_t fython_tramp_slot_211(int64_t a0);
extern int32_t fython_tramp_slot_213(void * a0, void * a1, uint64_t a2, int32_t a3, int32_t a4, int32_t a5);
extern uintptr_t fython_tramp_slot_214(void * a0, void * a1, int64_t a2);
extern uintptr_t fython_tramp_slot_216(void * a0, int64_t a1, int64_t a2);
extern uintptr_t fython_tramp_slot_217(void * a0);
extern int32_t fython_tramp_slot_219(void * a0);
extern uint64_t fython_tramp_slot_220(void * a0);
extern uint64_t fython_tramp_slot_221(void * a0);
extern uintptr_t fython_tramp_slot_222(void * a0, void * a1, int32_t a2);
extern uintptr_t fython_tramp_slot_223(void * a0, int32_t a1);
extern uintptr_t fython_tramp_slot_224(void * a0);
extern uintptr_t fython_tramp_slot_225(void * a0);
extern uintptr_t fython_tramp_slot_226(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_228(void * a0);
extern uintptr_t fython_tramp_slot_230(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_231(void * a0, int64_t a1, int64_t a2);
extern int32_t fython_tramp_slot_232(void * a0);
extern int32_t fython_tramp_slot_233(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_234(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_237(void * a0);
extern uintptr_t fython_tramp_slot_238(void * a0);
extern uintptr_t fython_tramp_slot_239(void);
extern uintptr_t fython_tramp_slot_240(void * a0, void * a1, void * a2, void * a3, int32_t a4);
extern uintptr_t fython_tramp_slot_241(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_242(void * a0);
extern uintptr_t fython_tramp_slot_243(void * a0);
extern uintptr_t fython_tramp_slot_244(void * a0, void * a1);
extern void fython_tramp_slot_245(void * a0);
extern int32_t fython_tramp_slot_246(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_247(void * a0);
extern uintptr_t fython_tramp_slot_248(void * a0, void * a1, void * a2, void * a3);
extern uintptr_t fython_tramp_slot_249(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_250(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_251(void * a0, int64_t a1, void * a2);
extern uintptr_t fython_tramp_slot_252(void * a0, int64_t a1, void * a2);
extern int32_t fython_tramp_slot_253(void * a0);
extern uintptr_t fython_tramp_slot_254(void * a0, void * a1);
extern int64_t fython_tramp_slot_255(void * a0, int64_t a1, void * a2, int64_t a3, int64_t a4);
extern int64_t fython_tramp_slot_256(void * a0, uint32_t a1, int64_t a2, int64_t a3, int32_t a4);
extern uintptr_t fython_tramp_slot_257(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_258(int32_t a0);
extern uintptr_t fython_tramp_slot_259(void * a0, int64_t a1, int32_t a2);
extern int32_t fython_tramp_slot_260(void * a0, int64_t a1);
extern uintptr_t fython_tramp_slot_261(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_262(void);
extern int32_t fython_tramp_slot_263(void * a0);
extern int32_t fython_tramp_slot_264(void * a0);
extern uintptr_t fython_tramp_slot_265(void * a0, int32_t a1, uint8_t a2);
extern uintptr_t fython_tramp_slot_266(void * a0);
extern int32_t fython_tramp_slot_267(void * a0, void * a1, int32_t a2);
extern int64_t fython_tramp_slot_268(void * a0, void * a1);
extern int64_t fython_tramp_slot_269(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_270(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_271(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_272(void * a0, void * a1);
extern int32_t fython_tramp_slot_273(void * a0, void * a1, void * a2);
extern uintptr_t fython_tramp_slot_274(void * a0, void * a1);
extern uintptr_t fython_tramp_slot_275(void * a0, void * a1, void * a2);
extern int32_t fython_tramp_slot_276(void * a0);
extern uintptr_t fython_tramp_tp_alloc(void *a0, int64_t a1);
extern void fython_tramp_tp_free(void *a0);
extern uintptr_t fython_tramp_tp_new(void *a0, void *a1, void *a2);
extern int32_t fython_tramp_tp_init(void *a0, void *a1, void *a2);
extern void fython_tramp_tp_dealloc(void *a0);
extern uintptr_t fython_tramp_tp_repr(void *a0);
extern uintptr_t fython_tramp_tp_str(void *a0);
extern int64_t fython_tramp_tp_hash(void *a0);
extern uintptr_t fython_tramp_tp_iternext(void *a0);
extern uintptr_t fython_tramp_tp_descr_get(void *a0, void *a1, void *a2);
extern uintptr_t fython_tramp_dt_date_from_date(int32_t a0, int32_t a1, int32_t a2, void *a3);
extern uintptr_t fython_tramp_dt_datetime_from_date_and_time(int32_t a0, int32_t a1, int32_t a2, int32_t a3, int32_t a4, int32_t a5, int32_t a6, void *a7, void *a8);
extern uintptr_t fython_tramp_dt_time_from_time(int32_t a0, int32_t a1, int32_t a2, int32_t a3, void *a4, void *a5);
extern uintptr_t fython_tramp_dt_delta_from_delta(int32_t a0, int32_t a1, int32_t a2, int32_t a3, void *a4);
extern uintptr_t fython_tramp_dt_timezone_from_timezone(void *a0, void *a1);
extern uintptr_t fython_tramp_dt_datetime_from_timestamp(void *a0, void *a1, void *a2);
extern uintptr_t fython_tramp_dt_date_from_timestamp(void *a0, void *a1);
extern uintptr_t fython_tramp_dt_datetime_from_date_and_time_fold(int32_t a0, int32_t a1, int32_t a2, int32_t a3, int32_t a4, int32_t a5, int32_t a6, void *a7, int32_t a8, void *a9);
extern uintptr_t fython_tramp_dt_time_from_time_fold(int32_t a0, int32_t a1, int32_t a2, int32_t a3, void *a4, int32_t a5, void *a6);
*/
import "C"

import "unsafe"

// hasDirectCgoTrampolines reports whether direct //export C-ABI trampolines
// are compiled into this binary.
const hasDirectCgoTrampolines = true

// overrideHotDispatchSlots replaces the highest-frequency abi3 dispatch slots
// with direct //export C-ABI trampolines, bypassing purego.callbackWrap and
// reflect.Value.Call on every C-to-Go transition.
func overrideHotDispatchSlots(table []uintptr) {
	set := func(slot int, fn unsafe.Pointer) {
		if slot >= 0 && slot < len(table) {
			table[slot] = uintptr(fn)
		}
	}
	set(0, C.fython_tramp_long_from_long)
	set(2, C.fython_tramp_long_from_ulonglong)
	set(4, C.fython_tramp_long_as_long)
	set(8, C.fython_tramp_float_from_double)
	set(12, C.fython_tramp_unicode_from_str_size)
	set(14, C.fython_tramp_unicode_as_utf8_size)
	set(15, C.fython_tramp_bytes_from_str_size)
	set(16, C.fython_tramp_bytes_as_string)
	set(17, C.fython_tramp_bytes_size)
	set(18, C.fython_tramp_tuple_new)
	set(22, C.fython_tramp_tuple_size)
	set(23, C.fython_tramp_list_new)
	set(24, C.fython_tramp_list_append)
	set(28, C.fython_tramp_dict_new)
	set(31, C.fython_tramp_dict_setitem)
	set(33, C.fython_tramp_dict_next)
	set(60, C.fython_tramp_eval_save_thread)
	set(61, C.fython_tramp_eval_restore_thread)
	set(62, C.fython_tramp_dealloc)
	set(89, C.fython_tramp_get_constant_borrowed)
	set(91, C.fython_tramp_incref)
	set(92, C.fython_tramp_decref)
	set(98, C.fython_tramp_py_type)
	set(105, C.fython_tramp_object_getattr)
	set(106, C.fython_tramp_object_setattr)
	set(110, C.fython_tramp_type_get_flags)
	set(114, C.fython_tramp_type_get_slot)
	set(117, C.fython_tramp_unicode_eq_utf8_size)
	set(136, C.fython_tramp_object_isinstance)
	set(145, C.fython_tramp_set_add)
	set(156, C.fython_tramp_dict_getitem_ref)
	set(160, C.fython_tramp_unicode_new)
	set(166, C.fython_tramp_object_get_typedata)
	set(181, C.fython_tramp_set_new)
	set(197, C.fython_tramp_object_generic_setattr)
	set(206, C.fython_tramp_object_hasattr)
	set(210, C.fython_tramp_bytes_resize)
	set(212, C.fython_tramp_dict_setitem_knownhash_lh)
	set(215, C.fython_tramp_object_richcompare_bool)
	set(218, C.fython_tramp_dict_getitem)
	set(227, C.fython_tramp_unicode_from_kind_and_data)
	set(229, C.fython_tramp_unicode_get_length)
	set(235, C.fython_tramp_dict_setdefault_ref)
	set(236, C.fython_tramp_dict_getitem_knownhash)
	set(1, C.fython_tramp_slot_1)
	set(3, C.fython_tramp_slot_3)
	set(5, C.fython_tramp_slot_5)
	set(6, C.fython_tramp_slot_6)
	set(7, C.fython_tramp_slot_7)
	set(9, C.fython_tramp_slot_9)
	set(10, C.fython_tramp_slot_10)
	set(11, C.fython_tramp_slot_11)
	set(13, C.fython_tramp_slot_13)
	set(19, C.fython_tramp_slot_19)
	set(20, C.fython_tramp_slot_20)
	set(21, C.fython_tramp_slot_21)
	set(25, C.fython_tramp_slot_25)
	set(26, C.fython_tramp_slot_26)
	set(27, C.fython_tramp_slot_27)
	set(29, C.fython_tramp_slot_29)
	set(30, C.fython_tramp_slot_30)
	set(32, C.fython_tramp_slot_32)
	set(34, C.fython_tramp_slot_34)
	set(35, C.fython_tramp_slot_35)
	set(36, C.fython_tramp_slot_36)
	set(37, C.fython_tramp_slot_37)
	set(38, C.fython_tramp_slot_38)
	set(39, C.fython_tramp_slot_39)
	set(40, C.fython_tramp_slot_40)
	set(41, C.fython_tramp_slot_41)
	set(42, C.fython_tramp_slot_42)
	set(43, C.fython_tramp_slot_43)
	set(44, C.fython_tramp_slot_44)
	set(45, C.fython_tramp_slot_45)
	set(46, C.fython_tramp_slot_46)
	set(47, C.fython_tramp_slot_47)
	set(48, C.fython_tramp_slot_48)
	set(49, C.fython_tramp_slot_49)
	set(50, C.fython_tramp_slot_50)
	set(51, C.fython_tramp_slot_51)
	set(52, C.fython_tramp_slot_52)
	set(53, C.fython_tramp_slot_53)
	set(54, C.fython_tramp_slot_54)
	set(55, C.fython_tramp_slot_55)
	set(56, C.fython_tramp_slot_56)
	set(57, C.fython_tramp_slot_57)
	set(58, C.fython_tramp_slot_58)
	set(59, C.fython_tramp_slot_59)
	set(63, C.fython_tramp_slot_63)
	set(64, C.fython_tramp_slot_64)
	set(65, C.fython_tramp_slot_65)
	set(66, C.fython_tramp_slot_66)
	set(67, C.fython_tramp_slot_67)
	set(68, C.fython_tramp_slot_68)
	set(69, C.fython_tramp_slot_69)
	set(70, C.fython_tramp_slot_70)
	set(71, C.fython_tramp_slot_71)
	set(72, C.fython_tramp_slot_72)
	set(73, C.fython_tramp_slot_73)
	set(74, C.fython_tramp_slot_74)
	set(75, C.fython_tramp_slot_75)
	set(76, C.fython_tramp_slot_76)
	set(77, C.fython_tramp_slot_77)
	set(78, C.fython_tramp_slot_78)
	set(79, C.fython_tramp_slot_79)
	set(80, C.fython_tramp_slot_80)
	set(81, C.fython_tramp_slot_81)
	set(82, C.fython_tramp_slot_82)
	set(83, C.fython_tramp_slot_83)
	set(84, C.fython_tramp_slot_84)
	set(85, C.fython_tramp_slot_85)
	set(86, C.fython_tramp_slot_86)
	set(87, C.fython_tramp_slot_87)
	set(88, C.fython_tramp_slot_88)
	set(90, C.fython_tramp_slot_90)
	set(93, C.fython_tramp_slot_93)
	set(94, C.fython_tramp_slot_94)
	set(95, C.fython_tramp_slot_95)
	set(96, C.fython_tramp_slot_96)
	set(97, C.fython_tramp_slot_97)
	set(99, C.fython_tramp_slot_99)
	set(100, C.fython_tramp_slot_100)
	set(101, C.fython_tramp_slot_101)
	set(102, C.fython_tramp_slot_102)
	set(103, C.fython_tramp_slot_103)
	set(104, C.fython_tramp_slot_104)
	set(107, C.fython_tramp_slot_107)
	set(108, C.fython_tramp_slot_108)
	set(109, C.fython_tramp_slot_109)
	set(111, C.fython_tramp_slot_111)
	set(112, C.fython_tramp_slot_112)
	set(113, C.fython_tramp_slot_113)
	set(115, C.fython_tramp_slot_115)
	set(116, C.fython_tramp_slot_116)
	set(118, C.fython_tramp_slot_118)
	set(119, C.fython_tramp_slot_119)
	set(120, C.fython_tramp_slot_120)
	set(121, C.fython_tramp_slot_121)
	set(122, C.fython_tramp_slot_122)
	set(123, C.fython_tramp_slot_123)
	set(124, C.fython_tramp_slot_124)
	set(125, C.fython_tramp_slot_125)
	set(126, C.fython_tramp_slot_126)
	set(127, C.fython_tramp_slot_127)
	set(128, C.fython_tramp_slot_128)
	set(129, C.fython_tramp_slot_129)
	set(130, C.fython_tramp_slot_130)
	set(131, C.fython_tramp_slot_131)
	set(132, C.fython_tramp_slot_132)
	set(133, C.fython_tramp_slot_133)
	set(134, C.fython_tramp_slot_134)
	set(135, C.fython_tramp_slot_135)
	set(137, C.fython_tramp_slot_137)
	set(138, C.fython_tramp_slot_138)
	set(139, C.fython_tramp_slot_139)
	set(140, C.fython_tramp_slot_140)
	set(141, C.fython_tramp_slot_141)
	set(142, C.fython_tramp_slot_142)
	set(143, C.fython_tramp_slot_143)
	set(144, C.fython_tramp_slot_144)
	set(146, C.fython_tramp_slot_146)
	set(147, C.fython_tramp_slot_147)
	set(148, C.fython_tramp_slot_148)
	set(149, C.fython_tramp_slot_149)
	set(150, C.fython_tramp_slot_150)
	set(151, C.fython_tramp_slot_151)
	set(152, C.fython_tramp_slot_152)
	set(153, C.fython_tramp_slot_153)
	set(154, C.fython_tramp_slot_154)
	set(155, C.fython_tramp_slot_155)
	set(157, C.fython_tramp_slot_157)
	set(158, C.fython_tramp_slot_158)
	set(159, C.fython_tramp_slot_159)
	set(161, C.fython_tramp_slot_161)
	set(162, C.fython_tramp_slot_162)
	set(163, C.fython_tramp_slot_163)
	set(164, C.fython_tramp_slot_164)
	set(165, C.fython_tramp_slot_165)
	set(167, C.fython_tramp_slot_167)
	set(168, C.fython_tramp_slot_168)
	set(169, C.fython_tramp_slot_169)
	set(170, C.fython_tramp_slot_170)
	set(171, C.fython_tramp_slot_171)
	set(172, C.fython_tramp_slot_172)
	set(173, C.fython_tramp_slot_173)
	set(174, C.fython_tramp_slot_174)
	set(175, C.fython_tramp_slot_175)
	set(176, C.fython_tramp_slot_176)
	set(177, C.fython_tramp_slot_177)
	set(178, C.fython_tramp_slot_178)
	set(179, C.fython_tramp_slot_179)
	set(180, C.fython_tramp_slot_180)
	set(182, C.fython_tramp_slot_182)
	set(183, C.fython_tramp_slot_183)
	set(184, C.fython_tramp_slot_184)
	set(185, C.fython_tramp_slot_185)
	set(186, C.fython_tramp_slot_186)
	set(187, C.fython_tramp_slot_187)
	set(188, C.fython_tramp_slot_188)
	set(189, C.fython_tramp_slot_189)
	set(190, C.fython_tramp_slot_190)
	set(191, C.fython_tramp_slot_191)
	set(192, C.fython_tramp_slot_192)
	set(193, C.fython_tramp_slot_193)
	set(194, C.fython_tramp_slot_194)
	set(195, C.fython_tramp_slot_195)
	set(196, C.fython_tramp_slot_196)
	set(198, C.fython_tramp_slot_198)
	set(199, C.fython_tramp_slot_199)
	set(200, C.fython_tramp_slot_200)
	set(201, C.fython_tramp_slot_201)
	set(202, C.fython_tramp_slot_202)
	set(203, C.fython_tramp_slot_203)
	set(204, C.fython_tramp_slot_204)
	set(205, C.fython_tramp_slot_205)
	set(207, C.fython_tramp_slot_207)
	set(208, C.fython_tramp_slot_208)
	set(209, C.fython_tramp_slot_209)
	set(211, C.fython_tramp_slot_211)
	set(213, C.fython_tramp_slot_213)
	set(214, C.fython_tramp_slot_214)
	set(216, C.fython_tramp_slot_216)
	set(217, C.fython_tramp_slot_217)
	set(219, C.fython_tramp_slot_219)
	set(220, C.fython_tramp_slot_220)
	set(221, C.fython_tramp_slot_221)
	set(222, C.fython_tramp_slot_222)
	set(223, C.fython_tramp_slot_223)
	set(224, C.fython_tramp_slot_224)
	set(225, C.fython_tramp_slot_225)
	set(226, C.fython_tramp_slot_226)
	set(228, C.fython_tramp_slot_228)
	set(230, C.fython_tramp_slot_230)
	set(231, C.fython_tramp_slot_231)
	set(232, C.fython_tramp_slot_232)
	set(233, C.fython_tramp_slot_233)
	set(234, C.fython_tramp_slot_234)
	set(237, C.fython_tramp_slot_237)
	set(238, C.fython_tramp_slot_238)
	set(239, C.fython_tramp_slot_239)
	set(240, C.fython_tramp_slot_240)
	set(241, C.fython_tramp_slot_241)
	set(242, C.fython_tramp_slot_242)
	set(243, C.fython_tramp_slot_243)
	set(244, C.fython_tramp_slot_244)
	set(245, C.fython_tramp_slot_245)
	set(246, C.fython_tramp_slot_246)
	set(247, C.fython_tramp_slot_247)
	set(248, C.fython_tramp_slot_248)
	set(249, C.fython_tramp_slot_249)
	set(250, C.fython_tramp_slot_250)
	set(251, C.fython_tramp_slot_251)
	set(252, C.fython_tramp_slot_252)
	set(253, C.fython_tramp_slot_253)
	set(254, C.fython_tramp_slot_254)
	set(255, C.fython_tramp_slot_255)
	set(256, C.fython_tramp_slot_256)
	set(257, C.fython_tramp_slot_257)
	set(258, C.fython_tramp_slot_258)
	set(259, C.fython_tramp_slot_259)
	set(260, C.fython_tramp_slot_260)
	set(261, C.fython_tramp_slot_261)
	set(262, C.fython_tramp_slot_262)
	set(263, C.fython_tramp_slot_263)
	set(264, C.fython_tramp_slot_264)
	set(265, C.fython_tramp_slot_265)
	set(266, C.fython_tramp_slot_266)
	set(267, C.fython_tramp_slot_267)
	set(268, C.fython_tramp_slot_268)
	set(269, C.fython_tramp_slot_269)
	set(270, C.fython_tramp_slot_270)
	set(271, C.fython_tramp_slot_271)
	set(272, C.fython_tramp_slot_272)
	set(273, C.fython_tramp_slot_273)
	set(274, C.fython_tramp_slot_274)
	set(275, C.fython_tramp_slot_275)
	set(276, C.fython_tramp_slot_276)
}

func initGenericTpCallbackPtrs() (alloc, free, tpNew, tpInit, dealloc, repr, str, hash, iterNext, descrGet uintptr) {
	return uintptr(C.fython_tramp_tp_alloc),
		uintptr(C.fython_tramp_tp_free),
		uintptr(C.fython_tramp_tp_new),
		uintptr(C.fython_tramp_tp_init),
		uintptr(C.fython_tramp_tp_dealloc),
		uintptr(C.fython_tramp_tp_repr),
		uintptr(C.fython_tramp_tp_str),
		uintptr(C.fython_tramp_tp_hash),
		uintptr(C.fython_tramp_tp_iternext),
		uintptr(C.fython_tramp_tp_descr_get)
}

func initDateTimeCAPICallbackPtrs() (dateFromDate, dtFromDT, timeFromTime, deltaFromDelta, tzFromTZ, dtFromTS, dateFromTS, dtFromDTFold, timeFromTimeFold uintptr) {
	return uintptr(C.fython_tramp_dt_date_from_date),
		uintptr(C.fython_tramp_dt_datetime_from_date_and_time),
		uintptr(C.fython_tramp_dt_time_from_time),
		uintptr(C.fython_tramp_dt_delta_from_delta),
		uintptr(C.fython_tramp_dt_timezone_from_timezone),
		uintptr(C.fython_tramp_dt_datetime_from_timestamp),
		uintptr(C.fython_tramp_dt_date_from_timestamp),
		uintptr(C.fython_tramp_dt_datetime_from_date_and_time_fold),
		uintptr(C.fython_tramp_dt_time_from_time_fold)
}
