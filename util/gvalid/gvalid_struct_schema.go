// Copyright GoFrame Author(https://goframe.org). All Rights Reserved.
//
// This Source Code Form is subject to the terms of the MIT License.
// If a copy of the MIT was not distributed with this file,
// You can obtain one at https://github.com/gogf/gf.

// This file implements the type-level validation metadata schema, which is
// cached per struct type and reused across validations when the Validator
// cache is enabled, replacing the per-validation gstructs.FieldMap and
// gstructs.TagFields walks.

package gvalid

import (
	"reflect"
	"sync"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/os/gstructs"
	"github.com/gogf/gf/v2/util/gmeta"
)

// structSchemaTagField is the precomputed metadata of one field with validation tag,
// corresponding to one entry of the gstructs.TagFields result.
type structSchemaTagField struct {
	name         string         // Field name, from Field.Name().
	vTag         string         // Raw validation tag value.
	parsed       parsedTagValue // Parsed alias name, rule and custom message of the validation tag value.
	priorityName string         // Tag priority name, from Field.TagPriorityName().
	isMeta       bool           // Whether the field type is gmeta.Meta; interface fields are checked by runtime value instead.
	index        []int          // Composed field index path from the root struct.
	originalKind reflect.Kind   // Dereferenced kind of the field type.
	fieldType    reflect.Type   // Static type of the field.
}

// structSchemaField is the precomputed metadata of one field entry of the
// gstructs.FieldMap result, including fields flattened from embedded structs.
type structSchemaField struct {
	key              string       // Map key: the alias tag value or the field name.
	name             string       // Field name, from Field.Name().
	aliasTag         string       // Alias tag value of the FieldMap entry, empty if key is the field name.
	index            []int        // Composed field index path from the root struct.
	originalKind     reflect.Kind // Dereferenced kind of the field type.
	fieldType        reflect.Type // Static type of the field.
	embedded         bool         // Whether the field is an embedded struct field.
	noValidationTag  bool         // Whether the no-validation tag is present on the field.
	noValidationType bool         // Whether the non-interface field type implements iNoValidation.
}

// structSchema is the cached validation metadata of one struct type.
type structSchema struct {
	tagFields []structSchemaTagField // Fields with validation tag, in gstructs.TagFields order.
	fields    []structSchemaField    // FieldMap entries in deterministic insertion order.
}

var (
	// structSchemaCache caches validation schemas per struct type.
	// It is only used when Validator cache is enabled, sharing the same opt-in
	// semantics as parsedTagValueCache: the type set is bounded as the struct
	// types are statically declared. Do not enable the cache for dynamically
	// generated types, as the cache holds the type references, preventing them
	// from being collected.
	structSchemaCache sync.Map // map[reflect.Type]*structSchema

	// iNoValidationType is the reflect type of interface iNoValidation.
	iNoValidationType = reflect.TypeFor[iNoValidation]()

	// metaType is the reflect type of gmeta.Meta.
	metaType = reflect.TypeFor[gmeta.Meta]()
)

// getStructSchema retrieves and returns the cached validation schema of given struct type,
// building it at first use.
func getStructSchema(structType reflect.Type) (*structSchema, error) {
	if schema, ok := structSchemaCache.Load(structType); ok {
		return schema.(*structSchema), nil
	}
	schema, err := buildStructSchema(structType)
	if err != nil {
		return nil, err
	}
	stored, loaded := structSchemaCache.LoadOrStore(structType, schema)
	if loaded {
		return stored.(*structSchema), nil
	}
	return schema, nil
}

// buildStructSchema builds the validation schema for given struct type.
// The tag values, priority names and no-validation flags are resolved at build time,
// so changes of the gtag package state afterwards (gtag.StructTagPriority and dynamic
// tag variables set by gtag.Set/SetOver) do not take effect for the cached schema,
// the same assumption as parsedTagValueCache.
func buildStructSchema(structType reflect.Type) (*structSchema, error) {
	fieldBuilder := &structSchemaFieldBuilder{
		positions: make(map[string]int),
	}
	if err := fieldBuilder.build(
		structType,
		nil,
		map[reflect.Type]struct{}{structType: {}},
	); err != nil {
		return nil, err
	}
	return &structSchema{
		tagFields: buildStructSchemaTagFields(
			structType,
			nil,
			map[reflect.Type]struct{}{structType: {}},
		),
		fields: fieldBuilder.fields,
	}, nil
}

// buildStructSchemaTagFields walks given struct type and collects the fields with validation tag,
// following the same recursion and tag priority semantics as gstructs.TagFields.
func buildStructSchemaTagFields(
	structType reflect.Type,
	prefixIndex []int,
	ancestors map[reflect.Type]struct{},
) []structSchemaTagField {
	tagFields := make([]structSchemaTagField, 0)
	for i := 0; i < structType.NumField(); i++ {
		structField := structType.Field(i)
		if !structField.IsExported() {
			continue
		}
		field := &gstructs.Field{Field: structField}
		tagValue := structFieldTagPriorityValue(field, structTagPriority)
		if tagValue != "" {
			tagName, tagRule, tagMsg := parseTagValueCached(tagValue)
			tagFields = append(tagFields, structSchemaTagField{
				name: structField.Name,
				vTag: tagValue,
				parsed: parsedTagValue{
					field: tagName,
					rule:  tagRule,
					msg:   tagMsg,
				},
				priorityName: field.TagPriorityName(),
				isMeta:       structField.Type == metaType,
				index:        appendStructFieldIndex(prefixIndex, i),
				originalKind: originalKindOfStructType(structField.Type),
				fieldType:    structField.Type,
			})
		}
		if structField.Anonymous && originalKindOfStructType(structField.Type) == reflect.Struct {
			embeddedType := derefPointerType(structField.Type)
			// Stop at the pointer embedding cycle on the current ancestor path.
			if _, ok := ancestors[embeddedType]; ok {
				continue
			}
			ancestors[embeddedType] = struct{}{}
			tagFields = append(tagFields, buildStructSchemaTagFields(
				embeddedType,
				appendStructFieldIndex(prefixIndex, i),
				ancestors,
			)...)
			delete(ancestors, embeddedType)
		}
	}
	return tagFields
}

// structSchemaFieldBuilder accumulates FieldMap entries with deduplication.
// It keeps a deterministic insertion order and replicates the overwrite precedence of
// gstructs.FieldMap: top-level fields overwrite earlier entries with the same key, while
// entries merged from embedded structs only take absent keys.
type structSchemaFieldBuilder struct {
	fields    []structSchemaField // Field entries in insertion order.
	positions map[string]int      // Key to its position in fields.
}

// set appends the field entry, overwriting the existing entry with the same key if any.
func (b *structSchemaFieldBuilder) set(field structSchemaField) {
	if position, ok := b.positions[field.key]; ok {
		b.fields[position] = field
		return
	}
	b.positions[field.key] = len(b.fields)
	b.fields = append(b.fields, field)
}

// setIfAbsent appends the field entry only when its key is absent.
func (b *structSchemaFieldBuilder) setIfAbsent(field structSchemaField) {
	if _, ok := b.positions[field.key]; ok {
		return
	}
	b.positions[field.key] = len(b.fields)
	b.fields = append(b.fields, field)
}

// build walks given struct type and collects the FieldMap projection entries.
func (b *structSchemaFieldBuilder) build(
	structType reflect.Type,
	prefixIndex []int,
	ancestors map[reflect.Type]struct{},
) error {
	for i := 0; i < structType.NumField(); i++ {
		structField := structType.Field(i)
		if !structField.IsExported() {
			continue
		}
		field := &gstructs.Field{Field: structField}
		index := appendStructFieldIndex(prefixIndex, i)
		tagValue := structFieldTagPriorityValue(field, aliasNameTagPriority)
		if tagValue != "" {
			b.set(newStructSchemaField(structField, tagValue, index))
			continue
		}
		if structField.Anonymous {
			embeddedType := derefPointerType(structField.Type)
			if embeddedType.Kind() != reflect.Struct {
				// gstructs.FieldMap fails on embedding a non-struct type.
				return newInvalidStructObjectError()
			}
			if _, ok := ancestors[embeddedType]; !ok {
				ancestors[embeddedType] = struct{}{}
				subBuilder := &structSchemaFieldBuilder{
					positions: make(map[string]int),
				}
				err := subBuilder.build(embeddedType, index, ancestors)
				delete(ancestors, embeddedType)
				if err != nil {
					return err
				}
				for _, subField := range subBuilder.fields {
					b.setIfAbsent(subField)
				}
				continue
			}
		}
		b.set(newStructSchemaField(structField, "", index))
	}
	return nil
}

// newStructSchemaField creates the schema field entry for given struct field.
// The aliasTag is the alias tag value of the FieldMap entry, empty if key is the field name.
func newStructSchemaField(structField reflect.StructField, aliasTag string, index []int) structSchemaField {
	key := aliasTag
	if key == "" {
		key = structField.Name
	}
	field := &gstructs.Field{Field: structField}
	_, noValidationTag := field.TagLookup(noValidationTagName)
	return structSchemaField{
		key:             key,
		name:            structField.Name,
		aliasTag:        aliasTag,
		index:           index,
		originalKind:    originalKindOfStructType(structField.Type),
		fieldType:       structField.Type,
		embedded:        structField.Anonymous,
		noValidationTag: noValidationTag,
		noValidationType: structField.Type.Kind() != reflect.Interface &&
			structField.Type.Implements(iNoValidationType),
	}
}

// structFieldTagPriorityValue retrieves the tag value of given field from the priority tag array,
// following the same semantics as gstructs FieldMap/TagFields.
func structFieldTagPriorityValue(field *gstructs.Field, priority []string) string {
	var tagValue string
	for _, tagName := range priority {
		tagValue = field.Tag(tagName)
		if tagValue != "" && tagValue != "-" {
			break
		}
	}
	return tagValue
}

// appendStructFieldIndex returns a new field index path appending given index.
func appendStructFieldIndex(prefixIndex []int, index int) []int {
	indexPath := make([]int, len(prefixIndex)+1)
	copy(indexPath, prefixIndex)
	indexPath[len(prefixIndex)] = index
	return indexPath
}

// derefPointerType dereferences the pointer types of given type.
func derefPointerType(structType reflect.Type) reflect.Type {
	for structType.Kind() == reflect.Pointer {
		structType = structType.Elem()
	}
	return structType
}

// originalKindOfStructType returns the dereferenced kind of given type.
func originalKindOfStructType(structType reflect.Type) reflect.Kind {
	return derefPointerType(structType).Kind()
}

// newInvalidStructObjectError creates the error for a non-struct validation object,
// which matches the error created by gstructs getFieldValues.
func newInvalidStructObjectError() error {
	return gerror.NewCode(
		gcode.CodeInvalidParameter,
		"given value should be either type of struct/*struct/[]struct/[]*struct",
	)
}

// structValueOfObject converts given validation object to a struct reflect.Value.
// Keep it in sync with gstructs getFieldValues: the type resolution and nil/array/slice
// handling are the same, a nil pointer or an array/slice input is treated as the zero
// value of its element type.
func structValueOfObject(object any) (reflect.Value, error) {
	var (
		reflectValue reflect.Value
		reflectKind  reflect.Kind
	)
	if value, ok := object.(reflect.Value); ok {
		reflectValue = value
		reflectKind = reflectValue.Kind()
	} else {
		reflectValue = reflect.ValueOf(object)
		reflectKind = reflectValue.Kind()
	}
	for {
		switch reflectKind {
		case reflect.Pointer:
			if reflectValue.IsNil() {
				reflectValue = reflect.New(reflectValue.Type().Elem()).Elem()
				reflectKind = reflectValue.Kind()
			} else {
				reflectValue = reflectValue.Elem()
				reflectKind = reflectValue.Kind()
			}
		case reflect.Array, reflect.Slice:
			reflectValue = reflect.New(reflectValue.Type().Elem()).Elem()
			reflectKind = reflectValue.Kind()
		case reflect.Struct:
			return reflectValue, nil
		default:
			return reflect.Value{}, newInvalidStructObjectError()
		}
	}
}

// materializeFieldValue walks the composed field index path from the root struct value
// and returns the field value. A nil pointer on the path is substituted with the zero
// value of its element type, matching the "automatically create temporary struct"
// semantics of gstructs getFieldValues.
func materializeFieldValue(structValue reflect.Value, index []int) reflect.Value {
	fieldValue := structValue
	for i, fieldIndex := range index {
		fieldValue = fieldValue.Field(fieldIndex)
		if i == len(index)-1 {
			break
		}
		for fieldValue.Kind() == reflect.Pointer {
			if fieldValue.IsNil() {
				fieldValue = reflect.New(fieldValue.Type().Elem()).Elem()
			} else {
				fieldValue = fieldValue.Elem()
			}
		}
	}
	return fieldValue
}
