import { expect, test } from 'vitest'
import { handles } from '.'
import { notify } from './notify'

test('a notify Step tells whether it sends the video of the Recording that started its Run', () => {
  expect(notify.summary({ title: 'Garden', message: 'Someone', video: true }, undefined as never)).toEqual(['Garden', 'Someone', '+ video'])
  expect(notify.summary({ title: 'Garden', message: '' }, undefined as never)).toEqual(['Garden'])
})

test('a notify Step with a button adds the pressed output and tells its label', () => {
  expect(handles('notify', { title: 'Alarm off' }).outputs).toEqual(['then'])
  expect(handles('notify', { title: 'Alarm off', button: '  ' }).outputs).toEqual(['then'])
  expect(handles('notify', { title: 'Alarm off', button: 'Activate' }).outputs).toEqual(['then', 'pressed'])
  expect(notify.summary({ title: 'Alarm off', message: '', button: 'Activate' }, undefined as never)).toEqual(['Alarm off', 'button: Activate'])
  const notification = { title: 'Alarm off', message: '', button: 'Activate' }
  expect(notify.evidence?.({ step: 's', fired: ['then'], notification })).toEqual(['sent: Alarm off, button: Activate'])
})
