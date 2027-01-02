// Copyright GoFrame Author(https://goframe.org). All Rights Reserved.
//
// This Source Code Form is subject to the terms of the MIT License.
// If a copy of the MIT was not distributed with this file,
// You can obtain one at https://github.com/gogf/gf.

package gvalid

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/os/gstructs"
	"github.com/gogf/gf/v2/os/gtime"
	"github.com/gogf/gf/v2/test/gtest"
	"github.com/gogf/gf/v2/util/gmeta"
)

// validationErrorString formats the validation error maps into a deterministic string for comparison.
func validationErrorString(err Error) string {
	if err == nil {
		return ""
	}
	maps := make(map[string]map[string]string)
	for field, ruleMap := range err.Maps() {
		item := make(map[string]string, len(ruleMap))
		for rule, ruleErr := range ruleMap {
			item[rule] = ruleErr.Error()
		}
		maps[field] = item
	}
	return fmt.Sprintf("%v", maps)
}

// assertSameValidationResult asserts that the cached path and the uncached path
// produce the same validation result.
func assertSameValidationResult(t *gtest.T, cached, uncached Error) {
	t.Assert(validationErrorString(cached), validationErrorString(uncached))
}

// assertSchemaMatchesGstructs asserts that the schema projections match the
// gstructs.FieldMap and gstructs.TagFields results for given object.
func assertSchemaMatchesGstructs(t *gtest.T, object any) *structSchema {
	structValue, err := structValueOfObject(object)
	t.AssertNil(err)
	schema, err := getStructSchema(structValue.Type())
	t.AssertNil(err)

	fieldMap, err := gstructs.FieldMap(gstructs.FieldMapInput{
		Pointer:          object,
		PriorityTagArray: aliasNameTagPriority,
		RecursiveOption:  gstructs.RecursiveOptionEmbedded,
	})
	t.AssertNil(err)
	t.Assert(len(schema.fields), len(fieldMap))
	for _, field := range schema.fields {
		gstructsField, ok := fieldMap[field.key]
		t.Assert(ok, true)
		t.Assert(field.name, gstructsField.Name())
		t.Assert(field.aliasTag, gstructsField.TagValue)
		t.Assert(field.embedded, gstructsField.IsEmbedded())
		t.Assert(field.originalKind, gstructsField.OriginalKind())
		t.Assert(field.fieldType, gstructsField.Type().Type)
		_, noValidationTag := gstructsField.TagLookup(noValidationTagName)
		t.Assert(field.noValidationTag, noValidationTag)
		t.Assert(field.fieldType.Kind() != reflect.Interface &&
			field.fieldType.Implements(iNoValidationType), field.noValidationType)
		t.Assert(
			fmt.Sprintf("%#v", materializeFieldValue(structValue, field.index).Interface()),
			fmt.Sprintf("%#v", gstructsField.Value.Interface()),
		)
	}

	tagFields, err := gstructs.TagFields(object, structTagPriority)
	t.AssertNil(err)
	t.Assert(len(schema.tagFields), len(tagFields))
	for i, field := range schema.tagFields {
		gstructsField := tagFields[i]
		t.Assert(field.name, gstructsField.Name())
		t.Assert(field.vTag, gstructsField.TagValue)
		t.Assert(field.priorityName, gstructsField.TagPriorityName())
		t.Assert(field.originalKind, gstructsField.OriginalKind())
		t.Assert(field.fieldType, gstructsField.Type().Type)
		t.Assert(field.isMeta || field.fieldType.Kind() == reflect.Interface,
			gstructsField.Value.Interface() != nil && reflect.TypeOf(gstructsField.Value.Interface()) == metaType)
		t.Assert(
			fmt.Sprintf("%#v", materializeFieldValue(structValue, field.index).Interface()),
			fmt.Sprintf("%#v", gstructsField.Value.Interface()),
		)
	}
	return schema
}

// Test_StructSchema_Equivalence tests that the cached schema path produces the
// same validation results as the uncached gstructs path.
func Test_StructSchema_Equivalence(t *testing.T) {
	type PlainReq struct {
		Id    int    `json:"id"    v:"required|min:1"`
		Name  string `json:"name"  p:"userName" v:"required|length:1,30#name is invalid"`
		Email string `json:"email" v:"email"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		valid := PlainReq{Id: 1, Name: "john", Email: "john@example.com"}
		invalid := PlainReq{Id: 0, Name: "", Email: "bad"}
		assertSameValidationResult(t,
			New(true).Bail().Data(&valid).Run(ctx),
			New().Bail().Data(&valid).Run(ctx),
		)
		assertSameValidationResult(t,
			New(true).Data(&invalid).Run(ctx),
			New().Data(&invalid).Run(ctx),
		)
		// Assoc mode, which the HTTP request handling uses.
		assoc := map[string]any{"userName": "john"}
		assertSameValidationResult(t,
			New(true).Bail().Data(&invalid).Assoc(assoc).Run(ctx),
			New().Bail().Data(&invalid).Assoc(assoc).Run(ctx),
		)
		assertSameValidationResult(t,
			New(true).Data(&invalid).Assoc(map[string]any{"email": "bad"}).Run(ctx),
			New().Data(&invalid).Assoc(map[string]any{"email": "bad"}).Run(ctx),
		)
	})

	// Embedded value struct, embedded pointer struct and embedded nil pointer.
	type Base struct {
		BaseName string `v:"required" p:"baseName"`
	}
	type PtrBase struct {
		PtrName string `v:"required"`
		Shadow  string `p:"shadow" v:"required"`
	}
	type EmbeddedReq struct {
		Base
		*PtrBase
		Name string `p:"shadow" v:"required"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		zero := EmbeddedReq{}
		assertSameValidationResult(t,
			New(true).Bail().Data(&zero).Run(ctx),
			New().Bail().Data(&zero).Run(ctx),
		)
		assertSameValidationResult(t,
			New(true).Data(&zero).Run(ctx),
			New().Data(&zero).Run(ctx),
		)
		both := EmbeddedReq{Base: Base{BaseName: "base"}, PtrBase: &PtrBase{PtrName: "ptr"}}
		assertSameValidationResult(t,
			New(true).Data(&both).Run(ctx),
			New().Data(&both).Run(ctx),
		)
		// Assoc mode with nil embedded pointer.
		assoc := map[string]any{"baseName": "x", "ptrName": "y", "shadow": ""}
		assertSameValidationResult(t,
			New(true).Data(&zero).Assoc(assoc).Run(ctx),
			New().Data(&zero).Assoc(assoc).Run(ctx),
		)
	})

	// Duplicate validation tag values, no-validation tag, iNoValidation type and nested kinds.
	type dupChild struct {
		Name string `v:"required" p:"name"`
	}
	type DupReq struct {
		A      string      `v:"required"`
		B      string      `v:"required"`
		C      string      `v:"required" nv:"1"`
		When   *gtime.Time `v:"required"`
		List   []string    `v:"required"`
		Child  dupChild
		Map    map[string]dupChild
		Slice  []dupChild
		NoRule string
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		zero := DupReq{}
		assertSameValidationResult(t,
			New(true).Data(&zero).Run(ctx),
			New().Data(&zero).Run(ctx),
		)
		withTime := DupReq{When: gtime.Now()}
		assertSameValidationResult(t,
			New(true).Bail().Data(&withTime).Run(ctx),
			New().Bail().Data(&withTime).Run(ctx),
		)
	})

	// Custom rules from method []string/map[string]string and custom messages.
	type RulesReq struct {
		A string `p:"a"`
		B string `p:"b"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		obj := RulesReq{A: "1", B: "2"}
		sequenceRules := []string{"a@required", "b@required|length:3,5#b is invalid"}
		assertSameValidationResult(t,
			New(true).Data(&obj).Rules(sequenceRules).Run(ctx),
			New().Data(&obj).Rules(sequenceRules).Run(ctx),
		)
		mapRules := map[string]string{"a": "required|min:5", "b": "required"}
		assertSameValidationResult(t,
			New(true).Data(&obj).Rules(mapRules).Run(ctx),
			New().Data(&obj).Rules(mapRules).Run(ctx),
		)
		messages := CustomMsg{"a": map[string]string{"min": "a is too small"}}
		assertSameValidationResult(t,
			New(true).Data(&obj).Rules(mapRules).Messages(messages).Run(ctx),
			New().Data(&obj).Rules(mapRules).Messages(messages).Run(ctx),
		)
	})
}

// schemaMetaRuleFunc is the custom rule function for testing gmeta.Meta whole-struct rules.
func schemaMetaRuleFunc(_ context.Context, _ RuleFuncInput) error {
	return gerror.New("meta rule failed")
}

// Test_StructSchema_InterfaceFields tests interface-typed fields whose
// iNoValidation/gmeta.Meta assertion results depend on runtime values.
func Test_StructSchema_InterfaceFields(t *testing.T) {
	type IfaceReq struct {
		Time    any `v:"required"`
		AnyMeta any `v:"SchemaIfaceMetaRule"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		// The *gtime.Time value implements iNoValidation, which is skipped at runtime.
		obj := IfaceReq{Time: gtime.Now()}
		assertSameValidationResult(t,
			New(true).RuleFunc("SchemaIfaceMetaRule", schemaMetaRuleFunc).Data(&obj).Run(ctx),
			New().RuleFunc("SchemaIfaceMetaRule", schemaMetaRuleFunc).Data(&obj).Run(ctx),
		)
		t.AssertNil(New(true).Data(&obj).Run(ctx))

		// A plain value is validated normally.
		plain := IfaceReq{Time: "x"}
		assertSameValidationResult(t,
			New(true).Data(&plain).Run(ctx),
			New().Data(&plain).Run(ctx),
		)
		empty := IfaceReq{}
		assertSameValidationResult(t,
			New(true).Data(&empty).Run(ctx),
			New().Data(&empty).Run(ctx),
		)

		// A gmeta.Meta value in an interface field marks the rule as whole-struct rule at runtime.
		metaObj := IfaceReq{Time: "x", AnyMeta: gmeta.Meta{}}
		assertSameValidationResult(t,
			New(true).RuleFunc("SchemaIfaceMetaRule", schemaMetaRuleFunc).Data(&metaObj).Run(ctx),
			New().RuleFunc("SchemaIfaceMetaRule", schemaMetaRuleFunc).Data(&metaObj).Run(ctx),
		)
	})
}

// Test_StructSchema_MetaRule tests the embedded gmeta.Meta whole-struct rule.
func Test_StructSchema_MetaRule(t *testing.T) {
	type MetaReq struct {
		gmeta.Meta `v:"SchemaMetaRule"`
		Name       string
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		obj := MetaReq{Name: "john"}
		cachedErr := New(true).RuleFunc("SchemaMetaRule", schemaMetaRuleFunc).Data(&obj).Run(ctx)
		uncachedErr := New().RuleFunc("SchemaMetaRule", schemaMetaRuleFunc).Data(&obj).Run(ctx)
		t.AssertNE(cachedErr, nil)
		assertSameValidationResult(t, cachedErr, uncachedErr)
		assertSchemaMatchesGstructs(t, &obj)
	})
}

// Test_StructSchema_DuplicateKeyAndDAG tests the FieldMap overwrite precedence and
// the DAG repeated embedding expansion.
func Test_StructSchema_DuplicateKeyAndDAG(t *testing.T) {
	type ShadowBase struct {
		Name   string `p:"name" v:"required"`
		Shared string `p:"shared" v:"required"`
	}
	type ShadowReq struct {
		ShadowBase
		Name string `p:"name" v:"required"`
	}
	type ShadowReqReversed struct {
		Name string `p:"name" v:"required"`
		ShadowBase
	}
	type DAGBase struct {
		Shared string `v:"required" p:"shared"`
	}
	type DAGA struct {
		DAGBase
	}
	type DAGB struct {
		DAGBase
	}
	type DAGReq struct {
		DAGA
		DAGB
	}
	type DuplicateAliasReq struct {
		First  string `p:"dup" v:"required"`
		Second string `p:"dup" v:"required"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		shadow := ShadowReq{Name: "top"}
		assertSchemaMatchesGstructs(t, &shadow)
		assertSameValidationResult(t,
			New(true).Data(&shadow).Run(ctx),
			New().Data(&shadow).Run(ctx),
		)
		shadowReversed := ShadowReqReversed{Name: "top"}
		assertSchemaMatchesGstructs(t, &shadowReversed)
		assertSameValidationResult(t,
			New(true).Data(&shadowReversed).Run(ctx),
			New().Data(&shadowReversed).Run(ctx),
		)
		dag := DAGReq{DAGA: DAGA{DAGBase: DAGBase{Shared: "x"}}}
		schema := assertSchemaMatchesGstructs(t, &dag)
		// The DAG repeated embedding is expanded twice in TagFields order.
		sharedCount := 0
		for _, field := range schema.tagFields {
			if field.name == "Shared" {
				sharedCount++
			}
		}
		t.Assert(sharedCount, 2)
		assertSameValidationResult(t,
			New(true).Data(&dag).Run(ctx),
			New().Data(&dag).Run(ctx),
		)
		duplicateAlias := DuplicateAliasReq{First: "1", Second: ""}
		assertSchemaMatchesGstructs(t, &duplicateAlias)
		assertSameValidationResult(t,
			New(true).Data(&duplicateAlias).Run(ctx),
			New().Data(&duplicateAlias).Run(ctx),
		)
	})
}

// Test_StructSchema_InvalidObject tests the error for embedding a non-struct type,
// which fails in gstructs.FieldMap.
func Test_StructSchema_InvalidObject(t *testing.T) {
	type SchemaInt int
	type BadEmbedReq struct {
		SchemaInt
		Name string `v:"required"`
	}
	type BailChildA struct {
		AName string `v:"required"`
	}
	type BailChildB struct {
		BName string `v:"required"`
	}
	type BailNestedReq struct {
		A BailChildA
		B BailChildB
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		obj := BadEmbedReq{Name: "john"}
		cachedErr := New(true).Data(&obj).Run(ctx)
		uncachedErr := New().Data(&obj).Run(ctx)
		t.AssertNE(cachedErr, nil)
		assertSameValidationResult(t, cachedErr, uncachedErr)

		// The deterministic field order makes the bail result stable for nested struct fields.
		nested := BailNestedReq{}
		firstResult := validationErrorString(New(true).Bail().Data(&nested).Run(ctx))
		t.AssertNE(firstResult, "")
		t.Assert(strings.Contains(firstResult, "AName"), true)
		for i := 0; i < 20; i++ {
			t.Assert(validationErrorString(New(true).Bail().Data(&nested).Run(ctx)), firstResult)
		}
	})
}

// Test_StructSchema_CacheOptIn tests that the schema cache is only used by
// Validators created with New(true), and the schema is shared per type.
func Test_StructSchema_CacheOptIn(t *testing.T) {
	type CacheOptInReq struct {
		Name string `v:"required"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		structType := reflect.TypeOf(CacheOptInReq{})
		obj := CacheOptInReq{}
		t.AssertNE(New().Data(&obj).Run(ctx), nil)
		_, ok := structSchemaCache.Load(structType)
		t.Assert(ok, false)

		t.AssertNE(New(true).Data(&obj).Run(ctx), nil)
		cached, ok := structSchemaCache.Load(structType)
		t.Assert(ok, true)
		schema, err := getStructSchema(structType)
		t.AssertNil(err)
		t.Assert(cached.(*structSchema) == schema, true)
	})
}

// Test_StructSchema_ConcurrentFirstUse tests concurrent first schema builds.
func Test_StructSchema_ConcurrentFirstUse(t *testing.T) {
	type ConcurrentReq struct {
		Name string `v:"required" p:"name"`
		Age  int    `v:"between:1,100" p:"age"`
	}
	gtest.C(t, func(t *gtest.T) {
		ctx := context.Background()
		obj := ConcurrentReq{Name: "john", Age: 18}
		var (
			waitGroup sync.WaitGroup
			errors    = make(chan error, 32)
		)
		for i := 0; i < 32; i++ {
			waitGroup.Add(1)
			go func() {
				defer waitGroup.Done()
				if err := New(true).Bail().Data(&obj).Run(ctx); err != nil {
					errors <- err
				}
			}()
		}
		waitGroup.Wait()
		close(errors)
		for err := range errors {
			t.AssertNil(err)
		}
	})
}
